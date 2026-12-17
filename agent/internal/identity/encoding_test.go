package identity

import "testing"

func TestUnmarshalLenientSkipsUnknownFields(t *testing.T) {
	type v1 struct {
		A int `cbor:"a"`
	}
	type v2 struct {
		A int `cbor:"a"`
		B int `cbor:"b"`
	}
	b, err := Marshal(v2{A: 1, B: 2})
	if err != nil {
		t.Fatal(err)
	}
	var old v1
	if err := Unmarshal(b, &old); err == nil {
		t.Fatal("strict decoding accepted a field the receiver does not know")
	}
	if err := UnmarshalLenient(b, &old); err != nil || old.A != 1 {
		t.Fatalf("lenient decoding: %v, %+v", err, old)
	}
	// Still strict about the properties that matter for every message.
	dup := []byte{0xa2, 0x61, 'a', 0x01, 0x61, 'a', 0x02}
	if err := UnmarshalLenient(dup, &old); err == nil {
		t.Fatal("lenient decoding accepted a duplicate key")
	}
}

// A listing has room for a folder of any size a person has; a record that
// comes from somebody else does not get it.
func TestAListingHasRoomARecordDoesNot(t *testing.T) {
	type list struct {
		N []int `cbor:"n"`
	}
	// 131072 is what the library allows when no bound is given to it.
	for _, n := range []int{1 << 16, 1<<16 + 1, 1<<17 + 1} {
		b, err := Marshal(list{N: make([]int, n)})
		if err != nil {
			t.Fatal(err)
		}
		var got list
		if err := UnmarshalListing(b, &got); err != nil || len(got.N) != n {
			t.Errorf("a listing of %d: %d read, %v", n, len(got.N), err)
		}
		small := n <= 1<<16
		if err := Unmarshal(b, &list{}); (err == nil) != small {
			t.Errorf("a record of %d: %v", n, err)
		}
		if err := UnmarshalLenient(b, &list{}); (err == nil) != small {
			t.Errorf("a message of %d: %v", n, err)
		}
	}
	// As strict as a record about everything else.
	unknown, err := Marshal(struct {
		N []int `cbor:"n"`
		B int   `cbor:"b"`
	}{N: []int{1}, B: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := UnmarshalListing(unknown, &list{}); err == nil {
		t.Error("a listing with a field the reader does not know was accepted")
	}
	if err := UnmarshalListing([]byte{0xa2, 0x61, 'n', 0x80, 0x61, 'n', 0x80}, &list{}); err == nil {
		t.Error("a listing with a key twice was accepted")
	}
}
