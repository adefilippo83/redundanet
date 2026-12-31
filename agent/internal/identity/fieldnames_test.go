package identity

import (
	"bytes"
	"testing"
)

// A record has one form: a field is read under its own name, letter for
// letter. A name that differs only in case is an unknown field for the
// strict decoders, and is not taken for the field by the lenient one
// either. So a signed record cannot be written a second way that still
// decodes, verifies and encodes again as other bytes.
func TestAFieldIsReadUnderItsOwnNameOnly(t *testing.T) {
	type record struct {
		Name  string `cbor:"name"`
		Count int    `cbor:"count"`
	}
	type spelled struct {
		Name  string `cbor:"Name"`
		Count int    `cbor:"count"`
	}
	good, err := Marshal(record{Name: "x", Count: 1})
	if err != nil {
		t.Fatal(err)
	}
	other, err := Marshal(spelled{Name: "x", Count: 1})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(good, other) {
		t.Fatal("the two spellings encode alike")
	}
	for what, decode := range map[string]func([]byte, any) error{"the strict decoder": Unmarshal, "the decoder of listings": UnmarshalListing} {
		var r record
		if err := decode(good, &r); err != nil || r.Name != "x" || r.Count != 1 {
			t.Fatalf("%s, the record as it is written: %+v %v", what, r, err)
		}
		r = record{}
		if err := decode(other, &r); err == nil {
			t.Fatalf("%s read a field under a name of another case: %+v", what, r)
		}
	}
	var r record
	if err := UnmarshalLenient(other, &r); err != nil || r.Name != "" || r.Count != 1 {
		t.Fatalf("the lenient decoder took a name of another case for the field: %+v %v", r, err)
	}
}
