package seat

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

func testSeed(b byte) identity.Seed {
	var s identity.Seed
	for i := range s {
		s[i] = b + byte(i)
	}
	return s
}

func deviceOf(t *testing.T, b byte) *identity.DeviceKey {
	t.Helper()
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = b ^ byte(i*7)
	}
	d, err := identity.DeviceKeyFromSeed(raw)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// changed is another letter of the text's alphabet.
func changed(c byte) string {
	if c == 'A' {
		return "B"
	}
	return "A"
}

var testTime = time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)

// fixedSeat is a seat with nothing drawn: its device key, its date and its
// serial are given, so its text is the same at every run.
func fixedSeat(t *testing.T, roles ...string) *Seat {
	t.Helper()
	if len(roles) == 0 {
		roles = []string{identity.RoleSeat}
	}
	dev, keeper := deviceOf(t, 1), deviceOf(t, 2)
	sc, err := identity.Issue(testSeed(9), identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: roles, IssuedAt: testTime, Serial: 77})
	if err != nil {
		t.Fatal(err)
	}
	return &Seat{DeviceSeed: dev.Seed(), Certificate: *sc, Keeper: keeper.ID()}
}

// The text of a seat is pinned: a change to it is a change of format, and
// a seat that was lent before it would be read no longer.
func TestTheTextOfASeatIsPinned(t *testing.T) {
	s := fixedSeat(t)
	got, err := s.Text()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "rn3:seat:") || strings.ContainsAny(got, " \n\t") {
		t.Fatalf("a seat's text is one line with its prefix: %d bytes", len(got))
	}
	sum := sha256.Sum256([]byte(got))
	const want = "838e110c651de1ebc474bfe88d125976f6d100e8eed368f6c9c90b8d3048568d"
	if hex.EncodeToString(sum[:]) != want {
		t.Fatalf("the text of the fixed seat changed: its sha256 is %s and was %s (%d bytes)", hex.EncodeToString(sum[:]), want, len(got))
	}
	back, err := Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if back.Device() != s.Device() || back.Keeper != s.Keeper || back.Member() != s.Member() || back.Network() != "testnet" || string(back.DeviceSeed) != string(s.DeviceSeed) {
		t.Fatal("a seat did not come back from its text as it was")
	}
	again, err := back.Text()
	if err != nil || again != got {
		t.Fatalf("a seat read from its text writes another text: %v", err)
	}
}

// What is made is a seat: one role, a key of its own each time, and no
// secret of the member in it.
func TestMakeMakesASeat(t *testing.T) {
	seed := testSeed(9)
	keeper := deviceOf(t, 2).ID()
	a, err := Make(seed, "testnet", keeper, 5, testTime)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Make(seed, "testnet", keeper, 6, testTime)
	if err != nil {
		t.Fatal(err)
	}
	if a.Device() == b.Device() {
		t.Fatal("two seats have one device key")
	}
	for _, s := range []*Seat{a, b} {
		if !s.Certificate.Seat() || len(s.Certificate.Certificate.Roles) != 1 {
			t.Fatalf("a seat with the roles %v", s.Certificate.Certificate.Roles)
		}
		if s.Member() != seed.MemberKey() || s.Keeper != keeper {
			t.Fatal("a seat of another member, or kept by another device")
		}
		txt, err := s.Text()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := textEnc.DecodeString(strings.TrimPrefix(txt, textPrefix))
		if err != nil {
			t.Fatal(err)
		}
		// The record alone reads, and holds nothing but the three things.
		var rec text
		if err := identity.Unmarshal(raw[:len(raw)-textSum], &rec); err != nil {
			t.Fatal(err)
		}
		// The member secret, and the key a device with it makes objects'
		// keys from, are in no seat.
		secret := seed.Secret()
		for what, b := range map[string][]byte{"the member secret": secret[:], "the seed": seed[:], "the member's signing key": seed.SigningKey().Seed()} {
			if strings.Contains(string(raw), string(b)) {
				t.Fatalf("a seat's text holds %s", what)
			}
		}
	}
	if _, err := Make(seed, "testnet", identity.Key{}, 5, testTime); err == nil {
		t.Fatal("a seat was made that no device keeps")
	}
}

// A seat's text is read strictly, and what is wrong with one is said
// without a part of it.
func TestASeatsTextIsReadStrictly(t *testing.T) {
	good := fixedSeat(t)
	txt, err := good.Text()
	if err != nil {
		t.Fatal(err)
	}
	body := strings.TrimPrefix(txt, textPrefix)
	encode := func(v any) string {
		t.Helper()
		b, err := identity.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return textPrefix + textEnc.EncodeToString(append(b, sum(b)...))
	}
	other := deviceOf(t, 3)
	type more struct {
		V           int                        `cbor:"v"`
		DeviceSeed  []byte                     `cbor:"device_seed"`
		Certificate identity.SignedCertificate `cbor:"certificate"`
		Keeper      identity.Key               `cbor:"keeper"`
		Buckets     []string                   `cbor:"buckets"`
	}
	client := fixedSeat(t, identity.RoleClient)
	bad := map[string]string{
		"no prefix":                 body,
		"another prefix":            "rn3:inv:" + body,
		"cut":                       txt[:len(txt)-9],
		"a changed letter":          txt[:40] + changed(txt[40]) + txt[41:],
		"a changed last letter":     txt[:len(txt)-2] + changed(txt[len(txt)-2]) + txt[len(txt)-1:],
		"no sum":                    textPrefix + body[:len(body)-6],
		"not base64":                textPrefix + "!!!" + body,
		"too long":                  txt + strings.Repeat("A", textMax),
		"empty":                     textPrefix,
		"a later version":           encode(&text{V: 2, DeviceSeed: good.DeviceSeed, Certificate: good.Certificate, Keeper: good.Keeper}),
		"version 0":                 encode(&text{V: 0, DeviceSeed: good.DeviceSeed, Certificate: good.Certificate, Keeper: good.Keeper}),
		"one more field":            encode(&more{V: 1, DeviceSeed: good.DeviceSeed, Certificate: good.Certificate, Keeper: good.Keeper, Buckets: []string{"b"}}),
		"another device's key":      encode(&text{V: 1, DeviceSeed: other.Seed(), Certificate: good.Certificate, Keeper: good.Keeper}),
		"a short device key":        encode(&text{V: 1, DeviceSeed: good.DeviceSeed[:16], Certificate: good.Certificate, Keeper: good.Keeper}),
		"no keeping device":         encode(&text{V: 1, DeviceSeed: good.DeviceSeed, Certificate: good.Certificate}),
		"itself as keeping device":  encode(&text{V: 1, DeviceSeed: good.DeviceSeed, Certificate: good.Certificate, Keeper: good.Device()}),
		"a client's certificate":    encode(&text{V: 1, DeviceSeed: client.DeviceSeed, Certificate: client.Certificate, Keeper: client.Keeper}),
		"a certificate not signed":  encode(&text{V: 1, DeviceSeed: good.DeviceSeed, Certificate: identity.SignedCertificate{Certificate: good.Certificate.Certificate}, Keeper: good.Keeper}),
		"two seats on one line":     txt + txt,
		"a seat and something else": txt + " x",
	}
	for what, line := range bad {
		s, err := Parse(line)
		if err == nil || s != nil {
			t.Errorf("%s was read as a seat", what)
			continue
		}
		// Nothing of what was read is in the error: sixteen letters of
		// the text in a row would be a part of it.
		said := err.Error()
		for i := 0; i+16 <= len(body); i += 8 {
			if strings.Contains(said, body[i:i+16]) {
				t.Errorf("%s: the error repeats a part of the text", what)
				break
			}
		}
	}
	if _, err := Parse(encode(&text{V: 2, DeviceSeed: good.DeviceSeed, Certificate: good.Certificate, Keeper: good.Keeper})); err == nil || !strings.Contains(err.Error(), "later agent") {
		t.Errorf("a text of a later version is not said to be one: %v", err)
	}
	// Space around it is the file's, and not the text's.
	if _, err := Parse("  " + txt + "\r\n"); err != nil {
		t.Errorf("a seat with space around it: %v", err)
	}
	if _, err := client.Text(); err == nil {
		t.Error("a client's certificate was written as a seat")
	}
}

// A file of seats: one on a line each. Another line is an error, by its
// number and without its words.
func TestAFileOfSeats(t *testing.T) {
	seed, keeper := testSeed(9), deviceOf(t, 2).ID()
	var lines []string
	var want []identity.Key
	for i := 0; i < 3; i++ {
		s, err := Make(seed, "testnet", keeper, uint64(i+1), testTime)
		if err != nil {
			t.Fatal(err)
		}
		txt, err := s.Text()
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, txt)
		want = append(want, s.Device())
	}
	file := lines[0] + "\n\n" + lines[1] + "\r\n" + lines[2] + "\n" + lines[0] + "\n"
	got, err := ParseAll([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("%d seats read of a file with three, one of them twice", len(got))
	}
	for i, s := range got {
		if s.Device() != want[i] {
			t.Fatalf("seat %d is another", i+1)
		}
	}
	_, err = ParseAll([]byte(lines[0] + "\nsecret words here\n"))
	if err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("a line that is no seat: %v", err)
	}
	if got, err := ParseAll(nil); err != nil || len(got) != 0 {
		t.Fatalf("an empty file: %v", err)
	}
	if !IsText(" "+lines[0]) || IsText("rn3:inv:abc") {
		t.Fatal("IsText")
	}
}

// A device that took a seat keeps the seat's identity, with no secret of
// the member, and the key of the device that made it, in a file read
// strictly.
func TestTheKeeperOfATakenSeat(t *testing.T) {
	s := fixedSeat(t)
	dir := t.TempDir()
	st := s.State()
	if st.MemberSecret != (identity.MemberSecret{}) || !st.Certificate.Seat() || st.Network != "testnet" || st.Member != s.Member() {
		t.Fatalf("the identity of a taken seat: %+v", st.Certificate.Certificate)
	}
	if dev, err := st.Device(); err != nil || dev.ID() != s.Device() {
		t.Fatalf("the device key of a taken seat: %v", err)
	}
	if _, err := Keeper(dir, st); !errors.Is(err, ErrNoKeeper) {
		t.Fatalf("a seat's identity with no keeper file: %v", err)
	}
	if err := SaveKeeper(dir, s); err != nil {
		t.Fatal(err)
	}
	if k, err := Keeper(dir, st); err != nil || k != s.Keeper {
		t.Fatalf("the keeper of a taken seat: %v", err)
	}
	raw, err := os.ReadFile(KeeperFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "rn3:seat:") || len(raw) > 200 {
		t.Fatalf("the keeper file holds more than a key: %d bytes", len(raw))
	}
	good := string(raw)
	for what, text := range map[string]string{
		"empty":            "",
		"not JSON":         "keeper",
		"an unknown field": strings.Replace(good, `"version"`, `"more":1,"version"`, 1),
		"a later version":  strings.Replace(good, `"version":1`, `"version":2`, 1),
		"no key":           `{"version":1,"keeper":""}`,
		"a key cut short":  strings.Replace(good, s.Keeper.String(), s.Keeper.String()[:40], 1),
		"its own device":   strings.Replace(good, s.Keeper.String(), s.Device().String(), 1),
		"a second record":  good + good,
	} {
		if err := os.WriteFile(KeeperFile(dir), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Keeper(dir, st); err == nil {
			t.Errorf("a keeper file that is %s was read", what)
		}
	}
	// A device that is no seat has no keeper, whatever the file says.
	if err := os.WriteFile(KeeperFile(dir), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	other := fixedSeat(t, identity.RoleClient)
	if _, err := Keeper(dir, &identity.State{Network: "testnet", Member: other.Certificate.Certificate.Member, DeviceSeed: other.DeviceSeed, Certificate: other.Certificate}); err == nil {
		t.Fatal("a device that is no seat was given a keeper")
	}
}

// The devices that stand by for the one that made a seat are a file of
// their own, read strictly: the file that names that device is what it
// was, and an agent from before does not look for the other.
func TestTheStandbysOfATakenSeat(t *testing.T) {
	s := fixedSeat(t)
	dir := t.TempDir()
	st := s.State()
	if err := SaveKeeper(dir, s); err != nil {
		t.Fatal(err)
	}
	keeperFile, err := os.ReadFile(KeeperFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Standbys(dir, st); err != nil || got != nil {
		t.Fatalf("a seat with no list of standbys: %v %v", got, err)
	}
	a, b := deviceOf(t, 3).ID(), deviceOf(t, 4).ID()
	if err := SaveStandbys(dir, []identity.Key{a, b}); err != nil {
		t.Fatal(err)
	}
	if got, err := Standbys(dir, st); err != nil || len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("the standbys read back: %v %v", got, err)
	}
	raw, err := os.ReadFile(StandbysFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"version":1,"standbys":["` + a.String() + `","` + b.String() + `"]}` + "\n"; string(raw) != want {
		t.Fatalf("the file of the standbys: %s", raw)
	}
	if after, err := os.ReadFile(KeeperFile(dir)); err != nil || string(after) != string(keeperFile) {
		t.Fatalf("the file that names the device that made the seat changed: %s", after)
	}
	if k, err := Keeper(dir, st); err != nil || k != s.Keeper {
		t.Fatalf("the keeper beside a list of standbys: %v", err)
	}
	good := string(raw)
	for what, text := range map[string]string{
		"empty":            "",
		"not JSON":         "standbys",
		"an unknown field": strings.Replace(good, `"version"`, `"more":1,"version"`, 1),
		"a later version":  strings.Replace(good, `"version":1`, `"version":2`, 1),
		"no device":        `{"version":1,"standbys":[]}`,
		"a key cut short":  strings.Replace(good, a.String(), a.String()[:40], 1),
		"a device twice":   strings.Replace(good, b.String(), a.String(), 1),
		"its own device":   strings.Replace(good, a.String(), s.Device().String(), 1),
		"a second record":  good + good,
	} {
		if err := os.WriteFile(StandbysFile(dir), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := Standbys(dir, st); err == nil {
			t.Errorf("a file of standbys that is %s was read: %v", what, got)
		}
	}
	// No device stands by any longer: no file.
	if err := SaveStandbys(dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(StandbysFile(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an empty list left a file: %v", err)
	}
	if err := SaveStandbys(dir, nil); err != nil {
		t.Fatalf("an empty list where there is no file: %v", err)
	}
	if err := SaveStandbys(dir, make([]identity.Key, MaxStandbys+1)); err == nil {
		t.Fatal("more standbys than an issuer names were written")
	}
	if err := SaveStandbys(dir, []identity.Key{{}}); err == nil {
		t.Fatal("a standby with no key was written")
	}
}
