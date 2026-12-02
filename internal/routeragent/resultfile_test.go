package routeragent

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"cdnmesh/internal/storage"
)

const resultCSVFixture = "IP 地址,已发送,已接收,丢包率,平均延迟,下载速度(MB/s),地区码\n" +
	"104.21.74.239,4,4,0.00,48.01,8.93,HKG\n" +
	"172.66.196.31,4,4,0.00,50.53,7.11,HKG\n"

// router run rewrites the result CSV while router check reads it. Replacing the
// file in place truncates it first, so a reader landing mid-write parses nothing
// and PlanCheck reports "no candidates" for a file full of candidates.
func TestResultFileIsReadableWhileBeingReplaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Windows refuses to rename over a file another process holds open, so the
		// replace fails loudly here instead of being observed mid-flight. The
		// deployment targets are Linux, where rename over an open file is legal and
		// this test runs for real in CI.
		t.Skip("replace-by-rename cannot be observed on windows; covered on linux in CI")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "scan.csv")
	dst := filepath.Join(dir, "result.csv")
	for _, path := range []string{src, dst} {
		if err := os.WriteFile(path, []byte(resultCSVFixture), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	const writers, writerRounds = 16, 40
	const readers, readerRounds = 16, 600

	var wg sync.WaitGroup
	var failures atomic.Int64
	var firstFailure atomic.Value
	record := func(message string) {
		failures.Add(1)
		firstFailure.CompareAndSwap(nil, message)
	}

	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := 0; r < writerRounds; r++ {
				if err := replaceResultFile(src, dst); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := 0; r < readerRounds; r++ {
				items, err := ParseCSV(dst, 2)
				if err != nil {
					// A reader may be told the file is busy while it is being
					// replaced. That is loud and retryable, and never a silent
					// partial read.
					continue
				}
				if len(items) != 2 {
					record("reader saw " + strconv.Itoa(len(items)) + " of 2 candidates mid-write")
				}
			}
		}()
	}
	wg.Wait()

	if failures.Load() > 0 {
		t.Fatalf("%d reads saw a partial file (first: %v)", failures.Load(), firstFailure.Load())
	}
}

// replaceResultFile stands in for what Scan does with the finished CSV, calling
// the current production implementation so the failure is the shipped behaviour.
func replaceResultFile(src, dst string) error {
	return storage.CopyFile(src, dst)
}
