package report

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
)

// of is the changes that make the world's month one member's report: the
// statements that member's devices signed of the kinds such a report has,
// and that member's rows.
func (w *world) of(member identity.Seed, devices ...*identity.DeviceKey) changes {
	key, mine := member.MemberKey(), map[identity.Key]bool{}
	for _, d := range devices {
		mine[d.ID()] = true
	}
	return changes{
		entries: func(all []entry) []entry {
			var own []entry
			for _, e := range all {
				if mine[e.device.ID()] && memberKinds[e.kind] {
					own = append(own, e)
				}
			}
			return own
		},
		record: func(r *Record) {
			r.Member, r.Repairs = key, Repairs{Ordered: 1, Done: 1}
			var missing []Missing
			for _, m := range r.Missing {
				if mine[m.Device] {
					missing = append(missing, m)
				}
			}
			var placement []Placement
			for _, p := range r.Placement {
				if p.Member == key {
					placement = append(placement, p)
				}
			}
			var deletions []Deletion
			for _, d := range r.Deletions {
				if d.Member == key {
					deletions = append(deletions, d)
				}
			}
			var heard []Device
			for _, d := range r.Devices {
				if d.Member == key {
					heard = append(heard, d)
				}
			}
			r.Missing, r.Placement, r.Deletions, r.Devices = missing, placement, deletions, heard
		},
	}
}

// then makes one set of changes of two: the second's after the first's.
func then(a, b changes) changes {
	return changes{
		entries: func(e []entry) []entry {
			if a.entries != nil {
				e = a.entries(e)
			}
			if b.entries != nil {
				e = b.entries(e)
			}
			return e
		},
		record: func(r *Record) {
			if a.record != nil {
				a.record(r)
			}
			if b.record != nil {
				b.record(r)
			}
		},
	}
}

// A member's report: the record names the member, every row is that
// member's, and the file says nothing of what another member stored or of
// what a storage device holds.
func TestAMembersReport(t *testing.T) {
	w := newWorld(t)
	f := w.build(w.of(w.anna, w.laptop))
	res := Verify(f, w.trust())
	if !res.OK() {
		t.Fatalf("a member's report does not check: %q", res.Problems)
	}
	rec := res.Record
	if rec.V != VersionMember || !rec.OneMembers() || rec.Member != w.anna.MemberKey() {
		t.Fatalf("version %d of member %s", rec.V, rec.Member.Short())
	}
	// Her three restore tests and her four backup runs, with the number
	// the hub never had, her placement, her deletions and her laptop.
	if len(rec.Statements) != 7 || len(rec.Missing) != 1 || len(rec.Placement) != 1 || len(rec.Deletions) != 1 || len(rec.Devices) != 1 {
		t.Fatalf("%d statements, %d missing, %d placement, %d deletions, %d devices", len(rec.Statements), len(rec.Missing), len(rec.Placement), len(rec.Deletions), len(rec.Devices))
	}
	for _, c := range res.Statements {
		if !c.Good {
			t.Errorf("the %s number %d is not good", c.Listed.Kind, c.Listed.Seq)
		}
	}
	// Nothing of another member is in what the hub signed: no key of
	// bruno or of the member with the storage device, and none of their
	// devices.
	for name, key := range map[string]identity.Key{"bruno": w.bruno.MemberKey(), "bruno's device": w.bruno1.ID(), "site": w.site.MemberKey(), "the storage device": w.nas.ID()} {
		if bytes.Contains(f.Record, key[:]) {
			t.Errorf("anna's record has the key of %s", name)
		}
	}
	for name := range f.Statements {
		if !strings.Contains(name, w.laptop.ID().String()) {
			t.Errorf("anna's file has the statement %s", name)
		}
	}
	var out bytes.Buffer
	Print(&out, res)
	text := out.String()
	for _, want := range []string{
		"Evidence report of the member anna (" + w.anna.MemberKey().Short() + ") of the network testnet for December 2026 (UTC)\n",
		"one member's report: every row is that member's, and it says nothing of the network's other members\n",
		"SCRUBS, INVENTORIES AND RETENTION  not in a member's report: they are what a storage device says of what it holds, which is every member's\n",
		"PLACEMENT  the member's objects when the report was made",
		"REPAIRS  of the member's objects, ordered by the hub in the month: 1; done: 1; ended badly: 0\n",
		"DELETIONS  the member's objects that storage devices first reported deleted in the month\n",
		"DEVICES  the member's devices that the hub heard in the month\n",
		"the member anna (" + w.anna.MemberKey().Short() + ") is a member of those manifests, every statement is of a device that member certified, and the record names no other member\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the printed report lacks %q:\n%s", want, text)
		}
	}
	if !strings.HasSuffix(text, "\nok\n") {
		t.Errorf("the printed report does not end with ok:\n%s", text)
	}
	for _, other := range []string{"bruno", "nas-one", w.bruno.MemberKey().Short(), w.site.MemberKey().Short(), w.bruno1.ID().Short(), w.nas.ID().Short(), "Evidence report of the network"} {
		if strings.Contains(text, other) {
			t.Errorf("anna's printed report says %q:\n%s", other, text)
		}
	}

	// The whole network's report is version 1, as it was, and is printed
	// as the network's.
	whole := Verify(w.build(changes{}), w.trust())
	out.Reset()
	Print(&out, whole)
	if whole.Record.V != Version || whole.Record.OneMembers() || !whole.Record.Member.IsZero() || !strings.HasPrefix(out.String(), "Evidence report of the network testnet for December 2026 (UTC)\n") ||
		strings.Contains(out.String(), "one member's report") || !strings.Contains(out.String(), "\nSCRUBS  as each storage device signed them") {
		t.Errorf("the whole network's report is version %d and printed as:\n%s", whole.Record.V, out.String())
	}

	// A member that joined in the month is in a later revision than the
	// first, and its report checks.
	res = Verify(w.build(w.of(w.bruno, w.bruno1)), w.trust())
	if !res.OK() || len(res.Statements) != 2 {
		t.Errorf("the report of a member that joined in the month: %d statements, %q", len(res.Statements), res.Problems)
	}
	// A member whose one device is a storage device: what that device
	// signed is of every member, so its report has no statement, and
	// lists the device.
	res = Verify(w.build(w.of(w.site, w.nas)), w.trust())
	if !res.OK() || len(res.Statements) != 0 || len(res.Record.Devices) != 1 {
		t.Errorf("the report of a member with a storage device: %d statements, %d devices, %q", len(res.Statements), len(res.Record.Devices), res.Problems)
	}
	out.Reset()
	Print(&out, res)
	if text := out.String(); !strings.Contains(text, "Evidence report of the member site (") || !strings.Contains(text, "nas-one") || strings.Contains(text, "shares") {
		t.Errorf("the report of the member with the storage device is printed as:\n%s", text)
	}
}

// What a member's report is held to where its statements are checked:
// each is of a device that member certified, and the member is one the
// manifests list.
func TestMembersReportsThatDoNotCheck(t *testing.T) {
	w := newWorld(t)
	anna := w.of(w.anna, w.laptop)

	// A statement of another member's device, signed and certified as it
	// should be, in anna's report.
	f := w.build(changes{entries: func(all []entry) []entry {
		own := anna.entries(all)
		for _, e := range all {
			if e.device == w.bruno1 && e.kind == statement.KindBackup {
				own = append(own, e)
			}
		}
		return own
	}, record: anna.record})
	res := Verify(f, w.trust())
	if res.OK() || len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "the backup number 1 of device "+w.bruno1.ID().Short()+" is of a device of another member, in a report of the member "+w.anna.MemberKey().Short()) {
		t.Errorf("another member's statement in a member's report: %q", res.Problems)
	}
	for _, c := range res.Statements {
		if (c.Listed.Device == w.bruno1.ID()) == c.Good {
			t.Errorf("the %s number %d of device %s: good %v", c.Listed.Kind, c.Listed.Seq, c.Listed.Device.Short(), c.Good)
		}
	}

	// A member no revision of the report lists.
	nobody := seedOf(200)
	res = Verify(w.build(w.of(nobody)), w.trust())
	if res.OK() || len(res.Problems) != 1 || res.Problems[0] != "the report is of the member "+nobody.MemberKey().Short()+", which no revision of the report lists" {
		t.Errorf("the report of a member no revision lists: %q", res.Problems)
	}

	// With manifests that do not hold, nothing is said of the member: the
	// problems are the manifests'.
	res = Verify(w.build(anna), []identity.Key{w.stranger.Public()})
	if res.OK() || len(res.Problems) != 2 || !strings.Contains(res.Problems[0], "is not signed by an operator you trust") {
		t.Errorf("a member's report against a key that signed nothing: %q", res.Problems)
	}
}

// What is no record of a member's report, and what is no record of a
// whole network's because of a member.
func TestMembersRecordsThatAreNone(t *testing.T) {
	w := newWorld(t)
	good := w.build(w.of(w.anna, w.laptop))
	base, err := Parse(good.Record)
	if err != nil {
		t.Fatal(err)
	}
	whole, err := Parse(w.build(changes{}).Record)
	if err != nil {
		t.Fatal(err)
	}
	bruno, site := w.bruno.MemberKey(), w.site.MemberKey()
	sum := func(string) []byte { return whole.Statements[0].SHA256 }
	at := from.Add(11*24*time.Hour + 6*time.Minute)
	for name, change := range map[string]func(*Record){
		"version 2 and no member":         func(r *Record) { r.Member = identity.Key{} },
		"the placement of another member": func(r *Record) { r.Placement[0].Member = bruno },
		"the deletions of another member": func(r *Record) { r.Deletions[0].Member = bruno },
		"a device of another member":      func(r *Record) { r.Devices[0].Member = site },
		"a scrub": func(r *Record) {
			r.Statements = append(r.Statements, Statement{Kind: statement.KindScrub, Device: w.laptop.ID(), Seq: 1, SHA256: sum("a"), Received: at})
		},
		"an inventory": func(r *Record) {
			r.Statements = append(r.Statements, Statement{Kind: statement.KindInventory, Device: w.laptop.ID(), Seq: 1, SHA256: sum("a"), Received: at, Compared: ComparedAgrees})
		},
		"a retention": func(r *Record) {
			r.Statements = append(r.Statements, Statement{Kind: statement.KindRetention, Device: w.laptop.ID(), Seq: 1, SHA256: sum("a"), Received: at})
		},
		"missing numbers of a retention": func(r *Record) {
			r.Missing = append(r.Missing, Missing{Kind: statement.KindRetention, Device: w.laptop.ID(), First: 1, Last: 2})
		},
		"a kind nobody knows": func(r *Record) {
			r.Statements = append(r.Statements, Statement{Kind: "tomorrow", Device: w.laptop.ID(), Seq: 1, SHA256: sum("a"), Received: at})
		},
		"missing numbers of a scrub": func(r *Record) {
			r.Missing = append(r.Missing, Missing{Kind: statement.KindScrub, Device: w.laptop.ID(), First: 1, Last: 2})
		},
		"missing numbers of another device": func(r *Record) { r.Missing[0].Device = w.bruno1.ID() },
	} {
		r := *base
		r.Statements, r.Missing = append([]Statement{}, base.Statements...), append([]Missing{}, base.Missing...)
		r.Placement, r.Deletions, r.Devices = append([]Placement{}, base.Placement...), append([]Deletion{}, base.Deletions...), append([]Device{}, base.Devices...)
		change(&r)
		sortRecord(&r)
		if _, _, err := Seal(w.hub, r); err == nil && name != "version 2 and no member" {
			t.Errorf("%s: sealed", name)
		}
		// And as bytes somebody else encoded and signed.
		r.V, r.Hub = VersionMember, w.hub.ID()
		body, err := identity.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(body); err == nil {
			t.Errorf("%s: read", name)
		}
		f := *good
		f.Record, f.Signature = body, w.hub.Sign(Domain, body)
		if res := Verify(&f, w.trust()); res.OK() || res.Record != nil || len(res.Problems) != 1 || !strings.HasPrefix(res.Problems[0], "the record does not read") {
			t.Errorf("%s: verified, or refused for another reason: %q", name, res.Problems)
		}
	}

	// A record of version 1 names no member: not anna, and not with an
	// empty field, which that version does not have. And no version after
	// the second is read.
	r := *whole
	r.Member = w.anna.MemberKey()
	body, err := identity.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(body); err == nil || !strings.Contains(err.Error(), "only a record of version 2 names a member") {
		t.Errorf("a record of version 1 with a member: %v", err)
	}
	var m map[string]any
	if err := identity.UnmarshalLenient(w.build(changes{}).Record, &m); err != nil {
		t.Fatal(err)
	}
	m["member"] = make([]byte, 32)
	if body, err = identity.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(body); err == nil || !strings.Contains(err.Error(), "only a record of version 2 names a member") {
		t.Errorf("a record of version 1 with an empty member: %v", err)
	}
	if err := identity.UnmarshalLenient(good.Record, &m); err != nil {
		t.Fatal(err)
	}
	m["v"] = 3
	if body, err = identity.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(body); err == nil || !strings.Contains(err.Error(), "version 3, and this program reads versions 1 and 2") {
		t.Errorf("a record of version 3: %v", err)
	}
}

// What a member's record's bytes are is pinned, as the whole network's
// are: a change to them is a change of format. The keys are made of
// fixed, published seeds and protect nothing.
func TestKnownAnswerOfAMembersReport(t *testing.T) {
	hub, dev := deviceOf(0xa0), deviceOf(0x20)
	member := seedOf(1).MemberKey()
	sum := func(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }
	r := Record{Network: network, Member: member, From: from, To: to, Made: made, Recorded: from.Add(6 * 24 * time.Hour),
		Revisions: []Revision{{Revision: 9, SHA256: sum("nine")}, {Revision: 10, SHA256: sum("ten"), Since: from.Add(5 * 24 * time.Hour)}},
		Statements: []Statement{{Kind: "backup", Device: dev.ID(), Seq: 1, SHA256: sum("a backup"), Received: from.Add(27 * time.Hour)},
			{Kind: "restore-test", Device: dev.ID(), Seq: 2, SHA256: sum("a test"), Received: from.Add(49 * time.Hour)}},
		Missing:   []Missing{{Kind: "restore-test", Device: dev.ID(), First: 1, Last: 1}},
		Placement: []Placement{{Member: member, Objects: 2887, Placed: 2882, UnderPlaced: 4, Unreadable: 1, Bytes: 617_000_000}},
		Repairs:   Repairs{Ordered: 3, Done: 2, Failed: 1},
		Deletions: []Deletion{{Member: member, Objects: 4}},
		Devices:   []Device{{Device: dev.ID(), Member: member, Roles: []string{"client"}, Days: 25, Version: "3.0.87"}}}
	body, sig, err := Seal(hub, r)
	if err != nil {
		t.Fatal(err)
	}
	const wantBody = "af61760262746f1a6b36ec80636875625820a48aad3f096dd27fd9ea9073631921c433c724f4f2d78b40f5fda2b8f67284d36466726f6d1a6b0e0e00" +
		"646d6164651a6b36ec9e666d656d6265725820adfb803f5041e815299ec043d77aab56b6bdf4fb9b79d2ce327abf01ac57169e676465766963657381" +
		"a56464617973181965726f6c65738166636c69656e7466646576696365582082ef03d118574a12a1cdf166dac3848196fd2ec9967bf8714d1f75b541" +
		"c7e911666d656d6265725820adfb803f5041e815299ec043d77aab56b6bdf4fb9b79d2ce327abf01ac57169e6776657273696f6e66332e302e383767" +
		"6d697373696e6781a4646b696e646c726573746f72652d74657374646c617374016566697273740166646576696365582082ef03d118574a12a1cdf1" +
		"66dac3848196fd2ec9967bf8714d1f75b541c7e911676e6574776f726b67746573746e65746772657061697273a364646f6e6502666661696c656401" +
		"676f72646572656403687265636f726465641a6b15f7006964656c6574696f6e7381a2666d656d6265725820adfb803f5041e815299ec043d77aab56" +
		"b6bdf4fb9b79d2ce327abf01ac57169e676f626a656374730469706c6163656d656e7481a66562797465731a24c6ac40666d656d6265725820adfb80" +
		"3f5041e815299ec043d77aab56b6bdf4fb9b79d2ce327abf01ac57169e66706c61636564190b42676f626a65637473190b476a756e7265616461626c" +
		"65016c756e6465725f706c6163656404697265766973696f6e7382a2667368613235365820edcd8e701a2df0cd66a39bae6aa156cf16fe2b9653ef65" +
		"f7d31742e2352421e4687265766973696f6e09a36573696e63651a6b14a580667368613235365820e4432baa90819aaef51d2a7f8e148bf7e679610f" +
		"3173752fabb4dcb2d0f418d3687265766973696f6e0a6a73746174656d656e747382a56373657101646b696e64666261636b75706664657669636558" +
		"2082ef03d118574a12a1cdf166dac3848196fd2ec9967bf8714d1f75b541c7e911667368613235365820a968d5c50a922d27bb0b3bd6ae2a844277ec" +
		"af681d1ca081fd5306603cdb51116872656365697665641a6b0f89b0a56373657102646b696e646c726573746f72652d746573746664657669636558" +
		"2082ef03d118574a12a1cdf166dac3848196fd2ec9967bf8714d1f75b541c7e911667368613235365820a82639b6f8c3a6e536d8cc562c3b86ff4b01" +
		"2c84ab230c1e5be649aa9ad26d216872656365697665641a6b10bf10"
	const wantSig = "6da7c0bdfc40b73f1ba4bba84be058a85090df8532dee815e5a960ac72e9ab2d2c9d77e9b477566675a33459848366855cd101838a115943ba633138eb43b40a"
	if got := hex.EncodeToString(body); got != wantBody {
		t.Errorf("the record encodes as\n%s", got)
	}
	if got := hex.EncodeToString(sig); got != wantSig {
		t.Errorf("the record is signed as\n%s", got)
	}
	back, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	if back.V != VersionMember || back.Member != member {
		t.Errorf("read back as version %d of %s", back.V, back.Member.Short())
	}
	again, err := identity.Marshal(back)
	if err != nil || !bytes.Equal(again, body) {
		t.Errorf("the record read back and encoded again is other bytes (%v)", err)
	}
	if err := identity.VerifyDevice(hub.ID(), Domain, body, sig); err != nil {
		t.Error(err)
	}
	// It is the whole network's record with one more field, and the whole
	// network's has no such field.
	if !bytes.Contains(body, append([]byte("fmember"), 0x58, 0x20)) {
		t.Error("a member's record does not carry the member where a record's fields are")
	}
	r.Member = identity.Key{}
	r.Placement, r.Deletions = nil, nil
	plain, _, err := Seal(hub, r)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := Parse(plain); err != nil || back.V != Version {
		t.Errorf("without a member the record is not the whole network's: %v", err)
	}
}
