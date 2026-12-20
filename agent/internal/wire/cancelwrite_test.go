package wire

import (
	"errors"
	"io"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

// The write half of an in-process stream is given up as a QUIC stream's
// is: a write that waits for the far side to read returns, and the far
// side's read fails with the code. After a Close there is nothing to
// give up: what was written is read to its end.
func TestALoopbacksWriteHalfIsGivenUp(t *testing.T) {
	near, far := Loopback()
	wrote := make(chan error, 1)
	go func() {
		// More than the window holds: the write waits for a reader.
		_, err := near.Write(make([]byte, loopbackWindow+1))
		wrote <- err
	}()
	select {
	case err := <-wrote:
		t.Fatalf("a write past the window returned with nobody reading: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	near.CancelWrite(7)
	select {
	case err := <-wrote:
		if err == nil {
			t.Fatal("a write whose half was given up returned without an error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a write is still waiting 10 s after its half was given up")
	}
	var se *quic.StreamError
	if _, err := far.Read(make([]byte, 1)); !errors.As(err, &se) || se.ErrorCode != 7 {
		t.Fatalf("the far side read %v from a write half given up with code 7", err)
	}

	near, far = Loopback()
	if _, err := near.Write([]byte("whole")); err != nil {
		t.Fatal(err)
	}
	_ = near.Close()
	near.CancelWrite(7)
	if b, err := io.ReadAll(far); err != nil || string(b) != "whole" {
		t.Fatalf("after a close, giving the write half up changed what the far side reads: %q %v", b, err)
	}
}
