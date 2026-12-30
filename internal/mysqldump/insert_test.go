package mysqldump

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDumpTableDataMixedValues(t *testing.T) {
	db, mock := getDB(t)
	t.Cleanup(func() { _ = db.Close() })
	dumper := NewMySQLDumper(db)
	dumper.mapBins["product"] = []string{"id"}
	dumper.InsertIntoLimit = 2
	columns := []string{"id", "name", "stock"}
	for range 2 {
		mock.ExpectQuery("SELECT \\* FROM `product` LIMIT 1").WillReturnRows(sqlmock.NewRows(columns))
	}
	mock.ExpectQuery("SELECT `id`, `name`, `stock` FROM `product`").WillReturnRows(sqlmock.NewRows(columns).
		AddRow([]byte{0, 0xff}, []byte{}, 42).
		AddRow([]byte{}, []byte("l'été\n"), nil).
		AddRow([]byte{1}, nil, 0))

	var output bytes.Buffer
	require.NoError(t, dumper.dumpTableData(t.Context(), &output, "product"))
	require.NoError(t, mock.ExpectationsWereMet())
	const header = "INSERT INTO `product` (`id`, `name`, `stock`) VALUES\n"
	assert.Equal(t, header+"( 0x00ff, '', '42' ),\n( NULL, 'l\\'été\\n', NULL );\n"+
		header+"( 0x01, NULL, '0' );\n", output.String())
}

func TestInsertWriterFaker(t *testing.T) {
	var output bytes.Buffer
	writer := NewMySQLDumper(nil).newInsertWriter(&output, "product", []string{"`name`"})
	values := []sql.RawBytes{[]byte(`{{- faker.Asciify("O'Brien") -}}`)}
	require.NoError(t, writer.writeRow(values))
	require.NoError(t, writer.flush())
	assert.Equal(t, "INSERT INTO `product` (`name`) VALUES\n( 'O\\'Brien' );\n", output.String())
}

type failedWriter struct{ err error }

func (w failedWriter) Write([]byte) (int, error) { return 0, w.err }

func TestInsertWriterWriteError(t *testing.T) {
	wantErr := errors.New("write failed")
	for _, tc := range []struct {
		name     string
		limit    int
		maxBytes int
	}{
		{
			name:  "row limit",
			limit: 2,
		},
		{
			name:     "byte limit",
			maxBytes: len("INSERT INTO `t` (`a`) VALUES\n( 'a' );\n") + 1,
		},
		{
			name: "final flush",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dumper := NewMySQLDumper(nil)
			dumper.InsertIntoLimit = tc.limit
			dumper.InsertIntoMaxBytes = tc.maxBytes
			writer := dumper.newInsertWriter(failedWriter{wantErr}, "t", []string{"`a`"})
			values := []sql.RawBytes{[]byte("a")}
			require.NoError(t, writer.writeRow(values))
			err := writer.writeRow(values)
			if tc.limit == 0 && tc.maxBytes == 0 {
				require.NoError(t, err)
				err = writer.flush()
			}
			assert.ErrorIs(t, err, wantErr)
		})
	}
}

func TestInsertWriterShortWrite(t *testing.T) {
	writer := NewMySQLDumper(nil).newInsertWriter(failedWriter{}, "t", []string{"`a`"})
	require.NoError(t, writer.writeRow([]sql.RawBytes{nil}))
	assert.ErrorIs(t, writer.flush(), io.ErrShortWrite)
}

func BenchmarkInsertWriter(b *testing.B) {
	dumper := NewMySQLDumper(nil)
	dumper.mapBins["product"] = []string{"id", "version_id"}
	columns := []string{"`id`", "`version_id`", "`name`", "`stock`", "`payload`", "`parent_id`"}
	values := []sql.RawBytes{
		[]byte("0123456789abcdef"), []byte("fedcba9876543210"),
		[]byte("L'été\n"), []byte("42"), []byte(`{"sku":"SW-42","active":true}`), nil,
	}
	writer := dumper.newInsertWriter(io.Discard, "product", columns)
	b.ReportAllocs()
	for b.Loop() {
		if err := writer.writeRow(values); err != nil {
			b.Fatal(err)
		}
	}
	require.NoError(b, writer.flush())
}
