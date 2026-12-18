/*
Copyright 2026 The Pixiu Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package sqlimport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

type Dialect uint8

const (
	MySQL Dialect = iota
	Postgres
)

type Statement struct {
	Text      string
	StartLine int
	EndOffset int64
}

const (
	scannerBufferSize = 64 << 10
	scannerCheckBytes = 64 << 10
)

var newlineBytes = []byte{'\n'}

type Scanner struct {
	rd        io.Reader
	buf       []byte
	pos       int
	end       int
	eof       bool
	readErr   error
	dialect   Dialect
	delimiter string
	line      int
	offset    int64
	maxBytes  int64
	scratch   []byte
}

func NewScanner(src io.Reader, dialect Dialect, maxBytes int64) *Scanner {
	s := &Scanner{
		rd: src, buf: make([]byte, scannerBufferSize), dialect: dialect,
		delimiter: ";", line: 1, maxBytes: maxBytes,
	}
	if head := s.peek(3); string(head) == "\xef\xbb\xbf" {
		s.pos = 3
		s.offset = 3
	}
	return s
}

// peek 保证缓冲区至少有 n 字节（读到 EOF 或出错为止），返回从当前位置开始可见的字节。
func (s *Scanner) peek(n int) []byte {
	for s.end-s.pos < n && !s.eof && s.readErr == nil {
		s.fillMore()
	}
	avail := s.end - s.pos
	if avail > n {
		avail = n
	}
	return s.buf[s.pos : s.pos+avail]
}

// avail 尝试读满 n 字节后，返回当前已缓冲的全部可消费字节。
func (s *Scanner) avail(n int) ([]byte, error) {
	for s.end-s.pos < n && !s.eof && s.readErr == nil {
		s.fillMore()
	}
	data := s.buf[s.pos:s.end]
	if len(data) == 0 {
		if s.readErr != nil {
			return nil, s.readErr
		}
		if s.eof {
			return nil, io.EOF
		}
	}
	return data, nil
}

func (s *Scanner) fillMore() {
	if s.pos > 0 {
		copy(s.buf, s.buf[s.pos:s.end])
		s.end -= s.pos
		s.pos = 0
	}
	if s.end == len(s.buf) {
		grown := make([]byte, len(s.buf)*2)
		copy(grown, s.buf[:s.end])
		s.buf = grown
	}
	n, err := s.rd.Read(s.buf[s.end:])
	s.end += n
	if err != nil {
		if errors.Is(err, io.EOF) {
			s.eof = true
		} else {
			s.readErr = err
		}
	}
}

func (s *Scanner) hasPrefix(value string) bool {
	if value == "" {
		return true
	}
	p := s.peek(len(value))
	return len(p) == len(value) && string(p) == value
}

func (s *Scanner) takeOne() (byte, error) {
	data, err := s.avail(1)
	if err != nil {
		return 0, err
	}
	ch := data[0]
	s.pos++
	s.offset++
	if ch == '\n' {
		s.line++
	}
	return ch, nil
}

func (s *Scanner) Next(ctx context.Context) (Statement, error) {
	text := s.scratch[:0]
	var quote byte
	var dollar string
	var backslash, lineComment, executable bool
	depth, startLine, checked := 0, s.line, 0

	// put 写入单字节；调用时 s.line 已计入当前换行，与旧逻辑保持一致。
	put := func(ch byte) error {
		if len(text) == 0 {
			startLine = s.line
			if ch == '\n' {
				startLine--
			}
		}
		if s.maxBytes > 0 && int64(len(text)) >= s.maxBytes {
			return fmt.Errorf("statement starting at line %d exceeds the %d byte limit", startLine, s.maxBytes)
		}
		text = append(text, ch)
		return nil
	}
	// appendRun 批量追加；调用方尚未把本段内容里的换行计入 s.line。
	appendRun := func(p []byte) error {
		if len(p) == 0 {
			return nil
		}
		if len(text) == 0 {
			startLine = s.line
		}
		if s.maxBytes > 0 && int64(len(text))+int64(len(p)) > s.maxBytes {
			return fmt.Errorf("statement starting at line %d exceeds the %d byte limit", startLine, s.maxBytes)
		}
		text = append(text, p...)
		return nil
	}

loop:
	for {
		switch {
		case lineComment:
			data, err := s.avail(1)
			if err != nil {
				if errors.Is(err, io.EOF) {
					break loop
				}
				return Statement{}, err
			}
			n := len(data)
			if idx := bytes.IndexByte(data, '\n'); idx >= 0 {
				n = idx + 1
			}
			chunk := data[:n]
			if err := appendRun(chunk); err != nil {
				return Statement{}, err
			}
			s.pos += n
			s.offset += int64(n)
			checked += n
			if chunk[n-1] == '\n' {
				s.line++
				lineComment = false
			}
			if checked >= scannerCheckBytes {
				checked = 0
				if err := ctx.Err(); err != nil {
					return Statement{}, err
				}
			}
			continue

		case depth > 0:
			data, err := s.avail(2)
			if err != nil {
				if errors.Is(err, io.EOF) {
					break loop
				}
				return Statement{}, err
			}
			i := 0
			if len(data) == 1 {
				i = 1
			} else {
				for i < len(data) && depth > 0 {
					ch := data[i]
					if ch == '*' {
						if i+1 < len(data) {
							if data[i+1] == '/' {
								i += 2
								depth--
								continue
							}
							i++
							continue
						}
						break
					}
					if s.dialect == Postgres && ch == '/' {
						if i+1 < len(data) {
							if data[i+1] == '*' {
								i += 2
								depth++
								continue
							}
							i++
							continue
						}
						break
					}
					i++
				}
				if i == 0 {
					i = 1
				}
			}
			chunk := data[:i]
			if err := appendRun(chunk); err != nil {
				return Statement{}, err
			}
			s.pos += i
			s.offset += int64(i)
			checked += i
			if n := bytes.Count(chunk, newlineBytes); n > 0 {
				s.line += n
			}
			if checked >= scannerCheckBytes {
				checked = 0
				if err := ctx.Err(); err != nil {
					return Statement{}, err
				}
			}
			continue

		case dollar != "":
			need := len(dollar)
			data, err := s.avail(need)
			if err != nil {
				if errors.Is(err, io.EOF) {
					break loop
				}
				return Statement{}, err
			}
			if len(data) < need {
				if err := appendRun(data); err != nil {
					return Statement{}, err
				}
				s.pos += len(data)
				s.offset += int64(len(data))
				checked += len(data)
				if n := bytes.Count(data, newlineBytes); n > 0 {
					s.line += n
				}
				continue
			}
			safe := len(data) - (need - 1)
			closing := -1
			for i := 0; i < safe; {
				j := bytes.IndexByte(data[i:safe], '$')
				if j < 0 {
					break
				}
				pos := i + j
				if string(data[pos+1:pos+need]) == dollar[1:] {
					closing = pos
					break
				}
				i = pos + 1
			}
			n := safe
			if closing >= 0 {
				n = closing + need
				dollar = ""
			}
			chunk := data[:n]
			if err := appendRun(chunk); err != nil {
				return Statement{}, err
			}
			s.pos += n
			s.offset += int64(n)
			checked += n
			if c := bytes.Count(chunk, newlineBytes); c > 0 {
				s.line += c
			}
			if checked >= scannerCheckBytes {
				checked = 0
				if err := ctx.Err(); err != nil {
					return Statement{}, err
				}
			}
			continue

		case quote != 0:
			data, err := s.avail(2)
			if err != nil {
				if errors.Is(err, io.EOF) {
					break loop
				}
				return Statement{}, err
			}
			i, closed := 0, false
			for i < len(data) {
				ch := data[i]
				if backslash && ch == '\\' {
					if i+1 < len(data) {
						i += 2
						continue
					}
					if s.eof || s.readErr != nil {
						return Statement{}, fmt.Errorf("invalid SQL escape at line %d: %w", s.line, io.EOF)
					}
					break
				}
				if ch == quote {
					if i+1 < len(data) {
						if data[i+1] == quote {
							i += 2
							continue
						}
						i++
						closed = true
						break
					}
					if s.eof || s.readErr != nil {
						i++
						closed = true
						break
					}
					break
				}
				i++
			}
			if i == 0 {
				i = 1
			}
			chunk := data[:i]
			if err := appendRun(chunk); err != nil {
				return Statement{}, err
			}
			s.pos += i
			s.offset += int64(i)
			checked += i
			if c := bytes.Count(chunk, newlineBytes); c > 0 {
				s.line += c
			}
			if closed {
				quote = 0
			}
			if checked >= scannerCheckBytes {
				checked = 0
				if err := ctx.Err(); err != nil {
					return Statement{}, err
				}
			}
			continue
		}

		data, err := s.avail(1)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break loop
			}
			return Statement{}, err
		}
		ch := data[0]
		s.pos++
		s.offset++
		checked++
		if ch == '\n' {
			s.line++
		}

		if ch == s.delimiter[0] && s.hasPrefix(s.delimiter[1:]) {
			extra := len(s.delimiter) - 1
			s.pos += extra
			s.offset += int64(extra)
			checked += extra
			if executable {
				st, err := s.statement(string(text), startLine)
				if cap(text) > 1<<20 {
					s.scratch = nil
				} else {
					s.scratch = text[:0]
				}
				return st, err
			}
			text = text[:0]
			if checked >= scannerCheckBytes {
				checked = 0
				if err := ctx.Err(); err != nil {
					return Statement{}, err
				}
			}
			continue
		}
		if !executable && s.dialect == MySQL && (ch == 'D' || ch == 'd') {
			tail := s.peek(9)
			if len(tail) == 9 && strings.EqualFold(string(tail[:8]), "ELIMITER") && isSpace(tail[8]) {
				if err := s.readDelimiter(); err != nil {
					return Statement{}, err
				}
				text = text[:0]
				continue
			}
		}
		if len(text) == 0 && isSpace(ch) {
			if checked >= scannerCheckBytes {
				checked = 0
				if err := ctx.Err(); err != nil {
					return Statement{}, err
				}
			}
			continue
		}
		if !executable && s.dialect == Postgres && ch == '\\' {
			return Statement{}, fmt.Errorf("psql commands are not supported at line %d; use an INSERT-based SQL export", s.line)
		}
		switch {
		case ch == '-' && s.hasPrefix("-") && s.isLineComment():
			if err := put(ch); err != nil {
				return Statement{}, err
			}
			lineComment = true
		case ch == '#' && s.dialect == MySQL:
			if err := put(ch); err != nil {
				return Statement{}, err
			}
			lineComment = true
		case ch == '/' && s.hasPrefix("*"):
			if err := put(ch); err != nil {
				return Statement{}, err
			}
			next, err := s.takeOne()
			if err != nil {
				return Statement{}, err
			}
			if err := put(next); err != nil {
				return Statement{}, err
			}
			depth = 1
			// MySQL version comments contain executable SQL.
			executable = executable || (s.dialect == MySQL && s.hasPrefix("!"))
		case ch == '\'' || ch == '"' || (ch == '`' && s.dialect == MySQL):
			quote = ch
			backslash = s.dialect == MySQL && ch != '`'
			if s.dialect == Postgres && ch == '\'' {
				n := len(text)
				backslash = n > 0 && (text[n-1] == 'E' || text[n-1] == 'e') &&
					(n == 1 || !isIdent(text[n-2]))
			}
			executable = true
			if err := put(ch); err != nil {
				return Statement{}, err
			}
		case ch == '$' && s.dialect == Postgres:
			n := len(text)
			if n == 0 || !isIdent(text[n-1]) {
				dollar = s.dollarTag()
			}
			if dollar != "" {
				if err := put(ch); err != nil {
					return Statement{}, err
				}
				tagLen := len(dollar) - 1
				tag := s.peek(tagLen)
				if len(tag) != tagLen {
					return Statement{}, fmt.Errorf("unterminated SQL dollar quote at line %d", s.line)
				}
				for _, b := range tag {
					if err := put(b); err != nil {
						return Statement{}, err
					}
				}
				s.pos += tagLen
				s.offset += int64(tagLen)
				executable = true
			} else {
				executable = true
				if err := put(ch); err != nil {
					return Statement{}, err
				}
			}
		default:
			executable = executable || !isSpace(ch)
			if err := put(ch); err != nil {
				return Statement{}, err
			}
		}
		if checked >= scannerCheckBytes {
			checked = 0
			if err := ctx.Err(); err != nil {
				return Statement{}, err
			}
		}
	}

	if quote != 0 || dollar != "" || depth > 0 {
		return Statement{}, fmt.Errorf("unterminated SQL quote or comment starting at line %d", startLine)
	}
	if executable {
		st, err := s.statement(string(text), startLine)
		if cap(text) > 1<<20 {
			s.scratch = nil
		} else {
			s.scratch = text[:0]
		}
		return st, err
	}
	return Statement{}, io.EOF
}

func (s *Scanner) isLineComment() bool {
	if s.dialect == Postgres {
		return true
	}
	head := s.peek(2)
	return len(head) < 2 || head[1] <= ' '
}

func (s *Scanner) readDelimiter() error {
	line := []byte{'D'}
	for {
		data, err := s.avail(1)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
		ch := data[0]
		s.pos++
		s.offset++
		if ch == '\n' {
			s.line++
			break
		}
		if len(line) >= 256 {
			return fmt.Errorf("invalid DELIMITER at line %d", s.line)
		}
		line = append(line, ch)
	}
	fields := strings.Fields(string(line))
	if len(fields) != 2 || len(fields[1]) > 16 || strings.ContainsAny(fields[1], "'\"`\\") {
		return fmt.Errorf("invalid DELIMITER at line %d", s.line)
	}
	s.delimiter = fields[1]
	return nil
}

func (s *Scanner) dollarTag() string {
	for i := 0; i < 128; i++ {
		head := s.peek(i + 1)
		if len(head) <= i {
			return ""
		}
		ch := head[i]
		if ch == '$' {
			return "$" + string(head)
		}
		if !(ch == '_' || ch >= 128 || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' ||
			i > 0 && ch >= '0' && ch <= '9') {
			return ""
		}
	}
	return ""
}

func (s *Scanner) statement(text string, line int) (Statement, error) {
	text = strings.TrimSpace(text)
	if s.dialect == Postgres && copyFromStdin(text) {
		return Statement{}, fmt.Errorf("COPY FROM STDIN is not supported at line %d; use an INSERT-based SQL export", line)
	}
	return Statement{Text: text, StartLine: line, EndOffset: s.offset}, nil
}

func isSpace(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '\f'
}

func isIdent(ch byte) bool {
	return ch == '_' || ch == '$' || ch >= 128 ||
		ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9'
}

func copyFromStdin(text string) bool {
	first, previous := "", ""
	for i := 0; i < len(text); {
		switch {
		case strings.HasPrefix(text[i:], "--"):
			if end := strings.IndexByte(text[i:], '\n'); end >= 0 {
				i += end + 1
			} else {
				return false
			}
		case strings.HasPrefix(text[i:], "/*"):
			depth := 1
			i += 2
			for i < len(text) && depth > 0 {
				if strings.HasPrefix(text[i:], "/*") {
					depth++
					i += 2
				} else if strings.HasPrefix(text[i:], "*/") {
					depth--
					i += 2
				} else {
					i++
				}
			}
		case text[i] == '\'' || text[i] == '"':
			quote := text[i]
			i++
			for i < len(text) {
				ch := text[i]
				i++
				if ch == quote {
					if i < len(text) && text[i] == quote {
						i++
					} else {
						break
					}
				}
			}
			previous = ""
		case isIdent(text[i]):
			start := i
			for i < len(text) && isIdent(text[i]) {
				i++
			}
			word := strings.ToUpper(text[start:i])
			if first == "" {
				first = word
				if first != "COPY" {
					return false
				}
			}
			if previous == "FROM" && word == "STDIN" {
				return true
			}
			previous = word
		default:
			if !isSpace(text[i]) {
				previous = ""
			}
			i++
		}
	}
	return false
}
