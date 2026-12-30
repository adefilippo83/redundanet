package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/release"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// ---- seats appoint NAME | seats revoke --made-before MOMENT ----
//
// An issuer (RFC 0007) is appointed with the phrase and with nothing
// else. `seats appoint` asks for it, holds it to this device's member,
// makes a key for the issuer, signs the appointment and has the running
// agent lend the buckets to every seat that issuer signs. The issuer's
// text is written once, to the output or to the file --out names, and
// nothing of it stays here: the agent is sent the appointment, which is
// no secret, and never the key.

// seatsAppoint is `redundanet seats appoint NAME`.
func seatsAppoint(c *api.Client, d, network, name string, buckets []string, readOnly bool, hours, days int, out string, yes bool) error {
	if hours < 1 || hours > identity.MaxSeatHours {
		return fmt.Errorf("--hours is how long a seat lasts, 1 to %d", identity.MaxSeatHours)
	}
	if days < 0 {
		return errors.New("--days is a number of days")
	}
	ctx, cancel := seatsAsk()
	list, err := seatsBook(ctx, c)
	var self *seatsSelf
	if err == nil {
		self, err = seatsDevice(ctx, c)
	}
	cancel()
	if err != nil {
		return err
	}
	// Before the phrase is asked for: what the agent would refuse
	// anyway, and what a person can still say no to.
	for _, s := range list.Seats {
		if s.Name == name && s.State == seat.Lent {
			return fmt.Errorf("%s is lent already. A lending is not changed, and an issuer's text is written once: appoint under another name, and end this one when its seats are no longer used", name)
		}
	}
	if err := seatsOlder(d, network, yes); err != nil {
		return err
	}
	seed, err := seatsPhrase(self)
	if err != nil {
		return err
	}
	defer seed.Zero()
	now := time.Now()
	var ends time.Time
	if days > 0 {
		ends = now.Add(time.Duration(days) * 24 * time.Hour)
	}
	is, err := seat.Appoint(seed, self.network, self.device, restoreSerial(), now, hours, ends)
	if err != nil {
		return err
	}
	text, err := is.Text()
	if err != nil {
		return err
	}
	// The file before the agent is asked, under another name: an
	// issuer's text is not here to be written a second time, so the
	// lending is not made before there is a place for it, and a file of
	// that name that was there is not touched until the lending is.
	tmp := ""
	if out != "" {
		tmp = out + ".new"
		if err := seatsWrite(tmp, []string{text}); err != nil {
			return fmt.Errorf("the issuer could not be written beside %s (%w): nothing was appointed", out, err)
		}
	}
	ctx, cancel = seatsAsk()
	notTold, err := c.SeatsAppoint(ctx, name, buckets, readOnly, &is.Appointment)
	cancel()
	if err != nil {
		if tmp != "" {
			_ = os.Remove(tmp)
		}
		return err
	}
	if tmp != "" {
		if err := os.Rename(tmp, out); err != nil {
			return fmt.Errorf("the issuer is appointed, and its file is %s and could not be given the name %s (%w): that file is the issuer", tmp, filepath.Base(out), err)
		}
	} else {
		// The issuer, one line, and nothing else on this output.
		fmt.Fprintln(seatsOut, text)
	}
	with := strings.Join(buckets, ", ")
	if readOnly {
		with += ", to read only"
	}
	fmt.Fprintf(seatsErr, "issuer appointed for %s: %s, with %s. It signs seats of %s", name, is.Key().Short(), with, seatHours(hours))
	if days > 0 {
		fmt.Fprintf(seatsErr, ", until %s", ends.UTC().Format("2006-01-02"))
	}
	fmt.Fprintln(seatsErr, ".")
	if readOnly {
		fmt.Fprintln(seatsErr, "The line is the issuer: whoever holds it signs seats that read those buckets, and change nothing in them, until redundanet seats end "+name+".")
	} else {
		fmt.Fprintln(seatsErr, "The line is the issuer: whoever holds it signs seats that read, write and delete in those buckets until redundanet seats end "+name+".")
	}
	fmt.Fprintln(seatsErr, "It is written once. This device kept nothing of it: a text that is lost is appointed again under another name.")
	if notTold != "" {
		fmt.Fprintf(seatsErr, "note: %s.\n", notTold)
	}
	fmt.Fprintln(seatsErr, "redundanet issuer --file FILE runs it; a device asks it for its seat with redundanet pod --seat-from ADDRESS --issuer "+is.Key().String())
	if out == "" && seatsOnTerminal() {
		fmt.Fprintln(seatsErr, "note: the issuer was shown on this terminal. redundanet seats appoint NAME ... --out FILE writes one to a file and shows nothing.")
	}
	return nil
}

// seatsHubs is the status addresses of the hubs this device knows. A
// test's is its own.
var seatsHubs = pairingRelays

// seatHours is a count of hours as it is said: "1 hour", "24 hours".
func seatHours[N int | uint32](n N) string {
	if n == 1 {
		return "1 hour"
	}
	return fmt.Sprintf("%d hours", n)
}

// seatsStatusFetch reads a hub's status. A test's is its own.
var seatsStatusFetch = func(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}

// storageBefore is the storage devices a hub's status lists that run a
// version before first, each as "name (version)", and whether any hub
// answered. A device that says no version is counted as before.
func storageBefore(ctx context.Context, hubs []string, first string) (older []string, asked bool) {
	for _, u := range hubs {
		fctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		raw, err := seatsStatusFetch(fctx, strings.TrimRight(u, "/")+"/status.json")
		cancel()
		if err != nil {
			continue
		}
		var st struct {
			Devices []struct {
				Device  string   `json:"device"`
				Name    string   `json:"name"`
				Roles   []string `json:"roles"`
				Version string   `json:"version"`
			} `json:"devices"`
		}
		if json.Unmarshal(raw, &st) != nil {
			continue
		}
		for _, dv := range st.Devices {
			storage := false
			for _, r := range dv.Roles {
				storage = storage || r == identity.RoleStorage
			}
			if !storage || dv.Version == "dev" || (dv.Version != "" && !release.Less(dv.Version, first)) {
				continue
			}
			name, v := dv.Name, dv.Version
			if name == "" {
				name = short(dv.Device)
			}
			if v == "" {
				v = "no version said"
			}
			older = append(older, fmt.Sprintf("%s (%s)", name, v))
		}
		sort.Strings(older)
		return older, true
	}
	return nil, false
}

// seatsOlder says which storage devices run a version that refuses a
// seat that ends, as a hub's status lists them, and asks before going
// on. It refuses nothing by itself: a network whose hub does not answer
// would then appoint no issuer, and the seats of an issuer store on the
// storage devices that know them.
func seatsOlder(d, network string, yes bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	older, asked := storageBefore(ctx, seatsHubs(d, network), issuerRead)
	switch {
	case !asked:
		fmt.Fprintf(seatsErr, "note: no hub said which versions the storage devices run. One before %s refuses a seat that ends, and what such a seat stores is answered 503 while too few know it.\n", issuerRead)
		return nil
	case len(older) == 0:
		return nil
	}
	fmt.Fprintf(seatsErr, "Storage devices that run a version before %s, and refuse a seat that ends: %s.\n", issuerRead, strings.Join(older, ", "))
	fmt.Fprintln(seatsErr, "A seat of this issuer stores only on the others. While too few of them know it, what its program stores is answered 503. They update themselves within an hour of a release.")
	if yes {
		return nil
	}
	answer, err := readLine("Type yes to appoint the issuer all the same: ")
	if err != nil {
		return err
	}
	if strings.TrimSpace(answer) != "yes" {
		return errors.New("nothing was appointed")
	}
	return nil
}

// madeBeforeMoment reads the moment of `seats revoke --made-before`:
// now, or a time. One that is still to come is refused: the record
// would end every seat made until then, and no later record takes it
// back.
func madeBeforeMoment(v string, now time.Time) (time.Time, error) {
	if v == "now" {
		return now.UTC().Truncate(time.Second), nil
	}
	var t time.Time
	var err error
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err = time.ParseInLocation(layout, v, time.UTC); err == nil {
			break
		}
	}
	if err != nil {
		return time.Time{}, errors.New("--made-before is now, or a time such as 2026-12-29T10:00:00Z or 2026-12-29")
	}
	if t.After(now) {
		return time.Time{}, errors.New("--made-before is a moment that has passed: a record for a later one would end every seat made until then, and no record takes it back")
	}
	return t.UTC().Truncate(time.Second), nil
}

// seatsRevokeBefore is `redundanet seats revoke --made-before MOMENT`:
// one record, signed with the phrase, that ends every seat of the
// member whose certificate is older than the moment and every issuer
// whose appointment is, on every device of the network: the ones that
// are lent and in use too. It is not one of the revocations a device
// keeps a bounded number of, and a device keeps one of it for a member,
// the latest. It touches no laptop, storage node or hub.
func seatsRevokeBefore(c *api.Client, moment string) error {
	before, err := madeBeforeMoment(moment, time.Now())
	if err != nil {
		return err
	}
	ctx, cancel := seatsAsk()
	self, err := seatsDevice(ctx, c)
	cancel()
	if err != nil {
		return err
	}
	fmt.Fprintf(seatsErr, "This ends every seat and every issuer of member %s made before %s, on every device of the network: the ones that are lent and in use too. It is not taken back.\n", self.member.Short(), before.Format(time.RFC3339))
	seed, err := seatsPhrase(self)
	if err != nil {
		return err
	}
	defer seed.Zero()
	rec, err := identity.EndSeats(seed, identity.SeatsEnded{Network: self.network, Before: before})
	if err != nil {
		return err
	}
	ctx, cancel = seatsAsk()
	rep, err := c.SeatsEndedBefore(ctx, rec)
	cancel()
	if err != nil {
		return err
	}
	fmt.Fprintf(seatsErr, "seats and issuers made before %s are ended: the record reached %d of %d storage servers and %d of %d hubs, and %d left this device's list.\n",
		before.Format(time.RFC3339), rep.Servers, rep.ServersTotal, rep.Hubs, rep.HubsTotal, rep.Left)
	if rep.Hubs == 0 && rep.Servers < rep.ServersTotal {
		return fmt.Errorf("it reached no hub and not every storage server: the same command again, with the same moment, hands it over again")
	}
	fmt.Fprintln(seatsErr, "A hub tells every device that connects. A device that runs a version before "+issuerRead+" does not know the record, and goes on admitting the seats it ends until it updates.")
	return nil
}
