package applog

import (
	"bytes"
	"context"
	"testing"
)

func FuzzTruncateLogRecord(f *testing.F) {
	f.Add([]byte("short"), uint16(64))
	f.Add([]byte("longer-than-limit"), uint16(4))
	f.Add([]byte{0, 10, 13, 255}, uint16(0))
	f.Add(bytes.Repeat([]byte("x"), 1024), uint16(32))
	f.Fuzz(func(t *testing.T, input []byte, limit uint16) {
		if len(input) > 16384 {
			t.Skip()
		}
		before := bytes.Clone(input)
		max := int(limit)
		actual := truncateRecord(input, max)
		if len(actual) > max {
			t.Fatalf("record length %d exceeds cap %d", len(actual), max)
		}
		if !bytes.Equal(input, before) {
			t.Fatal("truncation mutated caller buffer")
		}
		if len(input) <= max {
			if !bytes.Equal(actual, input) {
				t.Fatal("short record was modified")
			}
			return
		}
		marker := []byte(truncationMarker)
		if max <= len(marker) {
			if !bytes.Equal(actual, marker[:max]) {
				t.Fatal("truncated marker incorrect")
			}
			return
		}
		if !bytes.Equal(actual[:max-len(marker)], input[:max-len(marker)]) || !bytes.Equal(actual[max-len(marker):], marker) {
			t.Fatal("truncated log must preserve prefix followed by marker")
		}
	})
}

// Model the real filesystem archive rather than asserting merely "no panic".
// Small bounded records keep this fuzz target safe for repeated disk I/O.
func FuzzLogArchiveWriteExport(f *testing.F) {
	f.Add([]byte("first"), []byte("second"))
	f.Add(bytes.Repeat([]byte("A"), 130), bytes.Repeat([]byte("B"), 130))
	f.Add([]byte{0, 10, 13, 255}, []byte{0, 1, 2, 3})
	f.Fuzz(func(t *testing.T, a, b []byte) {
		if len(a)+len(b) > 4096 {
			t.Skip()
		}
		opts := testOptions()
		opts.MaxFileBytes = 128
		opts.MaxRecordBytes = 96
		opts.MaxTotalBytes = 4096
		opts.CleanupEveryBytes = 4096
		store, err := Open(t.TempDir(), opts)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		// Prefixes disambiguate the two records even when arbitrary inputs overlap.
		first := append([]byte("FIRST:"), a...)
		second := append([]byte("SECOND:"), b...)
		for _, input := range [][]byte{first, second} {
			written, err := store.Write(input)
			if err != nil || written != len(input) {
				t.Fatalf("Write=(%d,%v) want=%d", written, err, len(input))
			}
		}
		var output bytes.Buffer
		if err := store.Export(context.Background(), &output); err != nil {
			t.Fatal(err)
		}
		expectedFirst := truncateRecord(first, opts.MaxRecordBytes)
		expectedSecond := truncateRecord(second, opts.MaxRecordBytes)
		i := bytes.Index(output.Bytes(), expectedFirst)
		j := bytes.Index(output.Bytes(), expectedSecond)
		if i < 0 || j < 0 || i >= j {
			t.Fatalf("archive lost or reordered written records: first=%d second=%d", i, j)
		}
	})
}
