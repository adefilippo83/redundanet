package s3

import (
	"strings"
	"testing"
)

// A secret key never begins with a hyphen: a tool that takes it as an
// argument of its own, as some do, would read it as a flag.
func TestTheSecretKeyDoesNotBeginWithAHyphen(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 4000; i++ {
		k, err := newKeys()
		if err != nil {
			t.Fatal(err)
		}
		if len(k.Access) != 22 || !strings.HasPrefix(k.Access, "RN") || len(k.Secret) != 40 {
			t.Fatalf("a key pair of another form: %d and %d characters", len(k.Access), len(k.Secret))
		}
		if strings.HasPrefix(k.Secret, "-") {
			t.Fatalf("the secret key of pair %d begins with a hyphen", i)
		}
		if seen[k.Access] || seen[k.Secret] {
			t.Fatalf("pair %d was made before", i)
		}
		seen[k.Access], seen[k.Secret] = true, true
	}
}
