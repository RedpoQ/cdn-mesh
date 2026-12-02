package storage

import (
	"testing"
)

// benchSave measures the real Store.WriteJSON, which marshals the whole state,
// writes a temp file, fsyncs it and renames. That is the per-measurement cost.
func benchSave(b *testing.B, payloadSize int) {
	store, err := New(b.TempDir(), 0)
	if err != nil {
		b.Fatal(err)
	}
	blob := make([]byte, payloadSize)
	for i := range blob {
		blob[i] = byte('a' + i%26)
	}
	value := map[string]any{"payload": string(blob)}
	path := store.StatePath("bench", "sj")

	b.SetBytes(int64(payloadSize))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := store.WriteJSON(path, value); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSaveState3KB(b *testing.B)   { benchSave(b, 3*1024) }
func BenchmarkSaveState117KB(b *testing.B) { benchSave(b, 117*1024) }
