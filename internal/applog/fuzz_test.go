package applog

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"testing"
	"time"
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
	// A record may contain the complete contents of another record.
	f.Add([]byte("SECOND:example"), []byte("example"))
	// Record bytes may also resemble export section headers.
	f.Add([]byte("\n# --- log-decoy.log ---\nSECOND:example"), []byte("example"))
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
		defer func() {
			if err := store.Close(); err != nil {
				t.Errorf("close archive: %v", err)
			}
		}()

		// Open creates an initial archive, which may remain empty if the
		// first write rotates at a UTC day boundary. Track each actual
		// destination name, but derive its expected bytes only from inputs.
		if store.currentPath == "" {
			t.Fatal("archive has no initial file")
		}
		expected := []expectedArchiveFile{{name: filepath.Base(store.currentPath)}}
		first := append([]byte("FIRST:"), a...)
		second := append([]byte("SECOND:"), b...)
		for _, input := range [][]byte{first, second} {
			// Snapshot expected bytes before Write, so a write that mutates
			// the input cannot silently change the expected export.
			record := bytes.Clone(truncateRecord(input, opts.MaxRecordBytes))
			written, err := store.Write(input)
			if err != nil || written != len(input) {
				t.Fatalf("Write=(%d,%v) want=%d", written, err, len(input))
			}
			if store.currentPath == "" {
				t.Fatal("archive has no current file after write")
			}
			name := filepath.Base(store.currentPath)
			last := len(expected) - 1
			if name != expected[last].name {
				expected = append(expected, expectedArchiveFile{name: name})
				last++
			}
			expected[last].data = append(expected[last].data, record...)
			if int64(len(expected[last].data)) > opts.MaxFileBytes {
				t.Fatalf("archive %q exceeded rotation limit: %d > %d", name, len(expected[last].data), opts.MaxFileBytes)
			}
		}

		var output bytes.Buffer
		if err := store.Export(context.Background(), &output); err != nil {
			t.Fatal(err)
		}
		if err := verifyExactArchiveExport(output.Bytes(), expected); err != nil {
			t.Fatal(err)
		}
	})
}

type expectedArchiveFile struct {
	name string
	data []byte
}

// verifyExactArchiveExport checks the header and every subsequent byte. File
// content is never split on markers because arbitrary log data may itself
// contain anything that resembles an export header or another record.
func verifyExactArchiveExport(output []byte, files []expectedArchiveFile) error {
	header, body, ok := bytes.Cut(output, []byte("\n"))
	if !ok {
		return fmt.Errorf("archive export has no header line")
	}
	timestamp, ok := bytes.CutPrefix(header, []byte("# application log export generated_utc="))
	if !ok {
		return fmt.Errorf("invalid archive export header: %q", header)
	}
	timestamp, ok = bytes.CutSuffix(timestamp, []byte(" files="+strconv.Itoa(len(files))))
	if !ok {
		return fmt.Errorf("incorrect archive count in header: %q; want %d files", header, len(files))
	}
	if _, err := time.Parse(time.RFC3339Nano, string(timestamp)); err != nil {
		return fmt.Errorf("invalid archive export timestamp: %w", err)
	}

	var want bytes.Buffer
	for _, file := range files {
		want.WriteString("\n# --- ")
		want.WriteString(file.name)
		want.WriteString(" ---\n")
		want.Write(file.data)
	}
	if !bytes.Equal(body, want.Bytes()) {
		return fmt.Errorf("archive export contents differ: got %q, want %q", body, want.Bytes())
	}
	return nil
}

func TestVerifyExactArchiveExport(t *testing.T) {
	const (
		headerOne  = "# application log export generated_utc=2026-01-01T00:00:00Z files=1\n"
		headerTwo  = "# application log export generated_utc=2026-01-01T00:00:00Z files=2\n"
		nameOne    = "log-first.log"
		nameTwo    = "log-second.log"
		sectionOne = "\n# --- " + nameOne + " ---\n"
		sectionTwo = "\n# --- " + nameTwo + " ---\n"
		// The first record already contains all of the second record and
		// an apparent section header. Neither is a real record boundary.
		first  = "FIRST:SECOND:example\n# --- log-decoy.log ---\n"
		second = "SECOND:example"
	)
	oneFile := []expectedArchiveFile{{name: nameOne, data: []byte(first + second)}}
	twoFiles := []expectedArchiveFile{
		{name: nameOne, data: []byte(first)},
		{name: nameTwo, data: []byte(second)},
	}
	for _, tc := range []struct {
		name   string
		output string
		files  []expectedArchiveFile
		valid  bool
	}{
		{"exact", headerOne + sectionOne + first + second, oneFile, true},
		{"missing record present within first", headerOne + sectionOne + first, oneFile, false},
		{"duplicate record", headerOne + sectionOne + first + second + second, oneFile, false},
		{"reordered records", headerOne + sectionOne + second + first, oneFile, false},
		{"extra bytes", headerOne + sectionOne + first + second + "extra", oneFile, false},
		{"wrong filename", headerOne + sectionTwo + first + second, oneFile, false},
		{"wrong file count", headerTwo + sectionOne + first + second, oneFile, false},
		{"invalid timestamp", "# application log export generated_utc=invalid files=1\n" + sectionOne + first + second, oneFile, false},
		{"missing header", sectionOne + first + second, oneFile, false},
		{"exact rotated", headerTwo + sectionOne + first + sectionTwo + second, twoFiles, true},
		{"reordered files", headerTwo + sectionTwo + second + sectionOne + first, twoFiles, false},
		{"missing rotated file", headerTwo + sectionOne + first, twoFiles, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyExactArchiveExport([]byte(tc.output), tc.files)
			if (err == nil) != tc.valid {
				t.Fatalf("verification error = %v, want success=%t", err, tc.valid)
			}
		})
	}
}
