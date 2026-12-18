package mysqldump

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
)

const insertEnd = ";\n"

// insertWriter serializes one table at a time. Each worker owns its buffer.
type insertWriter struct {
	w        io.Writer
	header   string
	binary   []bool
	maxRows  int
	maxBytes int

	buf  []byte
	rows int
}

func (d *Dumper) newInsertWriter(w io.Writer, table string, columns []string) *insertWriter {
	s := &insertWriter{
		w:        w,
		header:   fmt.Sprintf("INSERT INTO `%s` (%s) VALUES\n", table, strings.Join(columns, ", ")),
		binary:   make([]bool, len(columns)),
		maxRows:  d.InsertIntoLimit,
		maxBytes: d.InsertIntoMaxBytes,
	}
	for i, column := range columns {
		s.binary[i] = d.isColumnBinary(table, column)
	}
	if s.maxRows <= 0 {
		s.maxRows = defaultInsertLimit
		if d.Quick {
			s.maxRows = 1
		}
	}
	if s.maxBytes <= 0 {
		s.maxBytes = DefaultInsertIntoMaxBytes
	}
	return s
}

func (s *insertWriter) writeRow(values []sql.RawBytes) error {
	if s.rows == 0 {
		s.buf = append(s.buf, s.header...)
	}
	start := len(s.buf)
	s.buf = append(s.buf, "( "...)
	for i, value := range values {
		if i > 0 {
			s.buf = append(s.buf, ", "...)
		}
		s.buf = appendSQLValue(s.buf, value, s.binary[i])
	}
	s.buf = append(s.buf, " )"+insertEnd...)

	// Keep the preceding statement complete until the escaped row size is known.
	// If it fits, turn the previous terminator into a row separator in place.
	if s.rows > 0 {
		if len(s.buf) > s.maxBytes {
			if err := s.write(s.buf[:start]); err != nil {
				return err
			}
			s.buf = append(s.buf[:len(s.header)], s.buf[start:]...)
			s.rows = 0
		} else {
			s.buf[start-len(insertEnd)] = ','
		}
	}
	s.rows++
	if s.rows == s.maxRows || len(s.buf) >= s.maxBytes {
		return s.flush()
	}
	return nil
}

func (s *insertWriter) flush() error {
	if s.rows == 0 {
		return nil
	}
	err := s.write(s.buf)
	// Don't retain an oversized blob for the rest of the table.
	if len(s.buf) > s.maxBytes {
		s.buf = nil
	} else {
		s.buf = s.buf[:0]
	}
	s.rows = 0
	return err
}

func (s *insertWriter) write(data []byte) error {
	n, err := s.w.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func appendSQLValue(dst, value []byte, binary bool) []byte {
	if value == nil || (binary && len(value) == 0) {
		return append(dst, "NULL"...)
	}
	if binary {
		return hex.AppendEncode(append(dst, "0x"...), value)
	}
	if bytes.Contains(value, []byte("faker.")) {
		value = []byte(replaceStringWithFakerWhenRequested(string(value)))
	}
	dst = append(dst, '\'')
	dst = appendEscaped(dst, value)
	return append(dst, '\'')
}
