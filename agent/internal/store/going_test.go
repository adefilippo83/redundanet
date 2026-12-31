package store

import (
	"bytes"
	"testing"
)

// A share that is going is left out of what another device is told, and
// of nothing else: the store still has it, reads it and counts it. Taking
// the mark away puts it back in the answer.
func TestAShareThatIsGoingIsLeftOutOfTheAnswer(t *testing.T) {
	st, _ := newStore(t)
	o := encode(t, newOwner(t, 1), data(3*4096+100, 9))
	owner, si := o.sd.Descriptor.Owner, o.sd.Descriptor.StorageIndex
	for n := uint8(0); n < 2; n++ {
		putAll(t, st, o, n)
	}
	answer := func() []uint8 {
		t.Helper()
		p, err := st.Answer(owner, si)
		if err != nil || p == nil {
			t.Fatalf("answer: %+v %v", p, err)
		}
		return p.Complete
	}
	if got := answer(); !bytes.Equal(got, []byte{0, 1}) {
		t.Fatalf("before any mark the answer has %v", got)
	}
	done := st.Going(owner, si, 1)
	if got := answer(); !bytes.Equal(got, []byte{0}) {
		t.Fatalf("with share 1 going the answer has %v", got)
	}
	if p, err := st.Has(owner, si); err != nil || !bytes.Equal(p.Complete, []byte{0, 1}) {
		t.Fatalf("the store's own count with a share going: %+v %v", p, err)
	}
	sh, err := st.OpenShare(owner, si, 1)
	if err != nil {
		t.Fatalf("a share that is going is not read: %v", err)
	}
	sh.Close()
	// A second mark on the same share is counted: one taken away leaves
	// the other.
	again := st.Going(owner, si, 1)
	done()
	if got := answer(); !bytes.Equal(got, []byte{0}) {
		t.Fatalf("with one of two marks taken away the answer has %v", got)
	}
	again()
	if got := answer(); !bytes.Equal(got, []byte{0, 1}) {
		t.Fatalf("after the marks were taken away the answer has %v", got)
	}
	// A mark is for one share number, and for no other.
	other := st.Going(owner, si, 0)
	defer other()
	if got := answer(); !bytes.Equal(got, []byte{1}) {
		t.Fatalf("with share 0 going the answer has %v", got)
	}
}
