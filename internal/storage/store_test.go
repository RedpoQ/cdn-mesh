package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadJSONLReturnsLastRecordsInOrder(t *testing.T) {
	store, err := New(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	long := `"` + strings.Repeat("x", 3*4096) + `"`
	cases := []struct {
		name  string
		text  string
		limit int
		want  []json.RawMessage
	}{
		{"empty", "", 10, []json.RawMessage{}},
		{"trailing newline", "1\n2\n3\n", 2, []json.RawMessage{[]byte("2"), []byte("3")}},
		{"unterminated last line", "1\n2\n3", 1, []json.RawMessage{[]byte("3")}},
		{"CRLF and blank row", "1\r\n\r\n3\r\n", 2, []json.RawMessage{[]byte(""), []byte("3")}},
		{"line spans blocks", "1\n" + long + "\n3\n", 2, []json.RawMessage{[]byte(long), []byte("3")}},
		{"limit exceeds count", "1\n2\n", 5, []json.RawMessage{[]byte("1"), []byte("2")}},
		{"whole file", "1\n2\n", 0, []json.RawMessage{[]byte("1"), []byte("2")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(store.Root, "logs", "test.jsonl")
			if err := os.WriteFile(path, []byte(tc.text), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := store.ReadJSONL("test", tc.limit)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %d records with different content, want %d", len(got), len(tc.want))
			}
		})
	}
}
