package logging

import (
	"bytes"
	"errors"
	"io"
	"syscall"
	"testing"
	"testing/synctest"
)

type flakySink struct {
	bytes.Buffer
	failure error
}

func (s *flakySink) Write(p []byte) (int, error) {
	if s.failure != nil {
		return 0, s.failure
	}
	return s.Buffer.Write(p)
}

func TestWriter_ResumesAfterFailedWrites(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var dst flakySink
		w := New(&dst)
		for _, failure := range []error{syscall.ENOSPC, syscall.EDQUOT, syscall.EPIPE, nil} {
			dst.failure = failure
			p := []byte("line\n")
			if _, err := w.Write(p); err != nil {
				t.Fatal(err)
			}
			p[0] = 'x'
			synctest.Wait()
		}
		w.Stop()
		if got := dst.String(); got != "line\n" {
			t.Fatalf("unexpected logs after recovery: %q", got)
		}
	})
}

func TestWriter_BlockedPipeDoesNotPreventShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, dst := io.Pipe()
		w := New(dst)
		if _, err := w.Write([]byte("blocked")); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for range cap(w.queue) {
			if _, err := w.Write([]byte("pending")); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := w.Write([]byte("discard")); !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("overflow: %v", err)
		}
		w.Stop()
		if _, err := w.Write([]byte("late")); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("write after stop: %v", err)
		}
		_ = r.Close()
		<-w.done
	})
}
