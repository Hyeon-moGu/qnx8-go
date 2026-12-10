// Command boltcheck writes a bbolt database, reopens it and reads every
// key back, then updates half of the keys in place and checks again:
//
//	boltcheck [-db FILE] [-keys N] [-tx T]
//
// bbolt reads pages through a read-only MAP_SHARED mapping of the file and
// writes them with pwrite, so this shows whether the mapping sees what
// was written (qnx/tests/facts/mmapfile.c). Each phase prints one line
// that ends in PASS or FAIL and names the first key or check that failed.
// A panic inside bbolt is caught and reported as the failure of its phase.
// The exit status is 1 if any phase failed.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	bolt "go.etcd.io/bbolt"

	"qnx8go/showcase/internal/check"
)

var (
	dbFile = flag.String("db", "boltcheck.db", "database file, removed first")
	nKeys  = flag.Int("keys", 10000, "keys")
	nTx    = flag.Int("tx", 100, "transactions to write them in")
)

const size = 100

var bucket = []byte("qnx")

func key(i int) []byte { return []byte(fmt.Sprintf("k%06d", i)) }

// value returns the value of key i in generation g. Generation 0 is the
// first write, and generation 1 is the update.
func value(i, g int) []byte { return check.Payload(uint64(g*10000000+i), size) }

// phase runs f, turning a panic into an error.
func phase(name string, f func() (string, error)) {
	start := time.Now()
	var detail string
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("panic: %v", r)
			}
		}()
		detail, err = f()
	}()
	if err != nil {
		if detail != "" {
			detail += "; "
		}
		check.Result(name, false, "%s%v (%.2f s)", detail, err, time.Since(start).Seconds())
		return
	}
	check.Result(name, true, "%s (%.2f s)", detail, time.Since(start).Seconds())
}

// verify reads every key and compares it with generation gen(i).
func verify(db *bolt.DB, gen func(int) int) (string, error) {
	found := 0
	err := db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		if b == nil {
			return errors.New("bucket missing")
		}
		for i := 1; i <= *nKeys; i++ {
			v := b.Get(key(i))
			if v == nil {
				return fmt.Errorf("first failure: key %s missing (%d keys found before it)", key(i), found)
			}
			if string(v) != string(value(i, gen(i))) {
				what := "unrecognised bytes"
				switch {
				case len(v) == size && string(v) == string(value(i, 0)):
					what = "the first value (the update is lost)"
				case len(v) == size && check.Valid(v, size):
					what = fmt.Sprintf("the value of sequence %d", check.Seq(v))
				}
				return fmt.Errorf("first failure: key %s holds %s, want generation %d", key(i), what, gen(i))
			}
			found++
		}
		if n := b.Stats().KeyN; n != *nKeys {
			return fmt.Errorf("bucket holds %d keys, want %d", n, *nKeys)
		}
		return nil
	})
	return fmt.Sprintf("%d of %d keys read back intact", found, *nKeys), err
}

// consistency runs bbolt's own check of the page structure.
func consistency(db *bolt.DB) (string, error) {
	var errs []error
	err := db.View(func(tx *bolt.Tx) error {
		for e := range tx.Check() {
			errs = append(errs, e)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(errs) > 0 {
		return fmt.Sprintf("tx.Check: %d errors", len(errs)), fmt.Errorf("first: %w", errs[0])
	}
	return "tx.Check: no errors", nil
}

func open() *bolt.DB {
	db, err := bolt.Open(*dbFile, 0o600, &bolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		check.Fatal("open", err)
	}
	return db
}

func main() {
	flag.Parse()
	os.Remove(*dbFile)
	per := *nKeys / *nTx
	fmt.Printf("# boltcheck: %d keys of %d bytes in %d transactions, file %s\n", *nKeys, size, *nTx, *dbFile)
	first := func(int) int { return 0 }
	updated := func(i int) int { return i % 2 }

	db := open()
	phase("write", func() (string, error) {
		for t := 0; t < *nTx; t++ {
			err := db.Update(func(tx *bolt.Tx) error {
				b, err := tx.CreateBucketIfNotExists(bucket)
				if err != nil {
					return err
				}
				for i := t*per + 1; i <= (t+1)*per; i++ {
					if err := b.Put(key(i), value(i, 0)); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return fmt.Sprintf("transaction %d of %d", t+1, *nTx), err
			}
		}
		return fmt.Sprintf("%d transactions committed", *nTx), nil
	})
	phase("read in the same process", func() (string, error) { return verify(db, first) })
	phase("consistency before close", func() (string, error) { return consistency(db) })
	db.Close()

	db = open()
	phase("read after reopen", func() (string, error) { return verify(db, first) })
	phase("consistency after reopen", func() (string, error) { return consistency(db) })
	phase("update half in place", func() (string, error) {
		for t := 0; t < *nTx/2; t++ {
			err := db.Update(func(tx *bolt.Tx) error {
				b := tx.Bucket(bucket)
				if b == nil {
					return errors.New("bucket missing")
				}
				for i := 2*t*per + 1; i <= 2*(t+1)*per; i++ {
					if i%2 == 1 {
						if err := b.Put(key(i), value(i, 1)); err != nil {
							return err
						}
					}
				}
				return nil
			})
			if err != nil {
				return fmt.Sprintf("transaction %d of %d", t+1, *nTx/2), err
			}
		}
		return fmt.Sprintf("%d keys updated in %d transactions", *nKeys/2, *nTx/2), nil
	})
	phase("read updates in the same process", func() (string, error) { return verify(db, updated) })
	db.Close()

	db = open()
	phase("read updates after reopen", func() (string, error) { return verify(db, updated) })
	phase("consistency at the end", func() (string, error) { return consistency(db) })
	db.Close()
	if fi, err := os.Stat(*dbFile); err == nil {
		fmt.Printf("# database file: %d bytes\n", fi.Size())
	}
	check.Exit()
}
