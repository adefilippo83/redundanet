package manifest

import (
	"strings"
	"testing"
)

// The retention lock is one key with one number under it. A manifest
// without it has no lock; one that writes it in any other shape is
// refused whole, since a lock read as none would be the worst reading.
func TestRetentionLock(t *testing.T) {
	f := newFixture(t)
	with := func(text string) string {
		return f.yaml(t, func(s *string) {
			*s = strings.Replace(*s, "  grace_days: 30\n", "  grace_days: 30\n"+text, 1)
		})
	}

	if m := mustParse(t, f.yaml(t)); m.Network.RetentionLock != nil || m.LockDays() != 0 {
		t.Fatalf("a manifest without the key has a lock: %+v", m.Network.RetentionLock)
	}
	var none *Manifest
	if none.LockDays() != 0 {
		t.Fatal("no manifest has a lock")
	}

	for _, text := range []string{"  retention_lock:\n    days: 90\n", "  retention_lock: {days: 90}\n"} {
		m := mustParse(t, with(text))
		if m.LockDays() != 90 {
			t.Fatalf("%q read as %d days", text, m.LockDays())
		}
		if errs := m.Validate().Errors(); len(errs) != 0 {
			t.Fatalf("%q: %v", text, errs)
		}
	}

	refused := map[string]string{
		"nothing under the key": "  retention_lock:\n",
		"a number in its place": "  retention_lock: 90\n",
		"a list":                "  retention_lock: [90]\n",
		"an empty map":          "  retention_lock: {}\n",
		"another key":           "  retention_lock: {day: 90}\n",
		"a second key":          "  retention_lock: {days: 90, until: 2027-01-01}\n",
		"days in words":         "  retention_lock: {days: ninety}\n",
		"days with a fraction":  "  retention_lock: {days: 90.5}\n",
		"days as a text":        "  retention_lock: {days: \"90\"}\n",
		"no days":               "  retention_lock: {days: }\n",
		"never":                 "  retention_lock: {days: never}\n",
	}
	for name, text := range refused {
		if m, err := Parse([]byte(with(text))); err == nil {
			t.Errorf("%s: parsed, as %d days", name, m.LockDays())
		} else if !strings.Contains(err.Error(), "retention_lock") {
			t.Errorf("%s: the error does not name the key: %v", name, err)
		}
	}

	// Its bounds: never weaker than no lock, and never so long that a
	// mistake cannot be taken back in a year.
	for days, ok := range map[string]bool{"-1": false, "0": false, "29": false, "30": true, "365": true, "366": false, "100000": false} {
		m := mustParse(t, with("  retention_lock: {days: "+days+"}\n"))
		found := false
		for _, e := range m.Validate().Errors() {
			found = found || strings.Contains(e.Msg, "retention_lock.days")
		}
		if found == ok {
			t.Errorf("%s days: valid %v, want %v", days, !found, ok)
		}
	}
}
