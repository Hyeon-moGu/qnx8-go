// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package slog2

import (
	"context"
	"encoding"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Levels of log/slog for the slog2 severities that slog has no level for.
const (
	LevelNotice   slog.Level = 2  // logged with severity Notice
	LevelCritical slog.Level = 12 // logged with severity Critical
)

// SeverityOf returns the severity a Handler gives a record of level l:
//
//	l >= LevelCritical               Critical
//	slog.LevelError <= l < 12        Error
//	slog.LevelWarn <= l < 8          Warning
//	slog.LevelInfo < l < 4           Notice
//	l == slog.LevelInfo              Info
//	slog.LevelDebug <= l < 0         Debug1
//	l < slog.LevelDebug              Debug2
func SeverityOf(l slog.Level) Severity {
	switch {
	case l >= LevelCritical:
		return Critical
	case l >= slog.LevelError:
		return Error
	case l >= slog.LevelWarn:
		return Warning
	case l > slog.LevelInfo:
		return Notice
	case l == slog.LevelInfo:
		return Info
	case l >= slog.LevelDebug:
		return Debug1
	}
	return Debug2
}

// HandlerOptions are options for a Handler. A nil *HandlerOptions is the
// zero value.
type HandlerOptions struct {
	// Level is the lowest level the Handler logs. Nil means
	// slog.LevelInfo.
	Level slog.Leveler
	// Code is the slog2 code of every message.
	Code uint16
}

// A Handler is a slog.Handler that writes to a slog2 Buffer. Each record
// is one slog2 message with the severity SeverityOf(level) and the code
// of the options. Its text is the message of the record, followed by the
// attributes as key=value, each after a space. The key of an attribute in
// a group is the name of the group, a dot and its key, as in g.key=value.
// A key or a value that is empty or holds a space, '=', '"', a character
// that is not printable or bytes that are not UTF-8 is quoted as a Go
// string literal. So is a message that holds a NUL byte. A message may
// span lines. slog2 records the time itself, so the Handler leaves out
// the time of the record. slog2 keeps 511 bytes of text (see Buffer.Log),
// so a longer record loses its end.
//
// Enabled reports false for a level below the Level of the options and
// for one whose severity the verbosity of the buffer set drops. A Handler
// is safe for concurrent use.
type Handler struct {
	b      *Buffer
	level  slog.Leveler
	code   uint16
	prefix string // the names of the groups of WithGroup, each followed by a dot
	attrs  []byte // the attributes of WithAttrs, rendered, each after a space
}

// NewHandler returns a Handler that writes to b.
func NewHandler(b *Buffer, opts *HandlerOptions) *Handler {
	h := &Handler{b: b, level: slog.LevelInfo}
	if opts != nil {
		if opts.Level != nil {
			h.level = opts.Level
		}
		h.code = opts.Code
	}
	return h
}

// Enabled reports whether h logs records of level l.
func (h *Handler) Enabled(_ context.Context, l slog.Level) bool {
	return l >= h.level.Level() && uint32(SeverityOf(l)) <= h.b.set.verbosity.Load()
}

// Handle writes r to the buffer.
func (h *Handler) Handle(_ context.Context, r slog.Record) error {
	bp := getBuf()
	buf := append(h.format((*bp)[:0], r), 0)
	err := h.b.write(SeverityOf(r.Level), h.code, buf)
	*bp = buf
	putBuf(bp)
	return err
}

// format appends the text of r to buf.
func (h *Handler) format(buf []byte, r slog.Record) []byte {
	start := len(buf)
	if strings.IndexByte(r.Message, 0) >= 0 {
		buf = strconv.AppendQuote(buf, r.Message)
	} else {
		buf = append(buf, r.Message...)
	}
	buf = append(buf, h.attrs...)
	r.Attrs(func(a slog.Attr) bool {
		buf = appendAttr(buf, h.prefix, a)
		return true
	})
	if r.Message == "" && len(buf) > start {
		buf = append(buf[:start], buf[start+1:]...) // the space before the first attribute
	}
	return buf
}

// WithAttrs returns a Handler that adds as to every record.
func (h *Handler) WithAttrs(as []slog.Attr) slog.Handler {
	if len(as) == 0 {
		return h
	}
	h2 := *h
	h2.attrs = slices.Clone(h.attrs)
	for _, a := range as {
		h2.attrs = appendAttr(h2.attrs, h.prefix, a)
	}
	return &h2
}

// WithGroup returns a Handler that puts the attributes added later in the
// group name.
func (h *Handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	h2 := *h
	h2.prefix = h.prefix + name + "."
	return &h2
}

// appendAttr appends a space and a as key=value, or the attributes of a
// group, each so. It leaves out an empty attribute and an empty group.
func appendAttr(buf []byte, prefix string, a slog.Attr) []byte {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return buf
	}
	if a.Value.Kind() == slog.KindGroup {
		if a.Key != "" {
			prefix += a.Key + "."
		}
		for _, g := range a.Value.Group() {
			buf = appendAttr(buf, prefix, g)
		}
		return buf
	}
	buf = append(buf, ' ')
	buf = appendString(buf, prefix+a.Key)
	buf = append(buf, '=')
	return appendValue(buf, a.Value)
}

func appendValue(buf []byte, v slog.Value) []byte {
	switch v.Kind() {
	case slog.KindString:
		return appendString(buf, v.String())
	case slog.KindInt64:
		return strconv.AppendInt(buf, v.Int64(), 10)
	case slog.KindUint64:
		return strconv.AppendUint(buf, v.Uint64(), 10)
	case slog.KindFloat64:
		return strconv.AppendFloat(buf, v.Float64(), 'g', -1, 64)
	case slog.KindBool:
		return strconv.AppendBool(buf, v.Bool())
	case slog.KindDuration:
		return appendString(buf, v.Duration().String())
	case slog.KindTime:
		return appendString(buf, v.Time().Format(time.RFC3339Nano))
	case slog.KindAny:
		return appendString(buf, anyString(v.Any()))
	}
	return appendString(buf, v.String())
}

// anyString formats x as package slog does for its text handler: an
// error with its Error method, a TextMarshaler with its MarshalText, a
// []byte as a string, and anything else with fmt.Sprint. A nil pointer
// whose method panics is "<nil>".
func anyString(x any) (s string) {
	defer func() {
		if r := recover(); r != nil {
			if v := reflect.ValueOf(x); v.Kind() == reflect.Pointer && v.IsNil() {
				s = "<nil>"
				return
			}
			s = fmt.Sprintf("!PANIC: %v", r)
		}
	}()
	switch x := x.(type) {
	case error:
		return x.Error()
	case encoding.TextMarshaler:
		b, err := x.MarshalText()
		if err != nil {
			return "!ERROR:" + err.Error()
		}
		return string(b)
	case []byte:
		return string(x)
	}
	return fmt.Sprint(x)
}

// appendString appends s, quoted if needsQuoting.
func appendString(buf []byte, s string) []byte {
	if needsQuoting(s) {
		return strconv.AppendQuote(buf, s)
	}
	return append(buf, s...)
}

func needsQuoting(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		if r == ' ' || r == '=' || r == '"' || r == utf8.RuneError || !unicode.IsPrint(r) {
			return true
		}
	}
	return false
}
