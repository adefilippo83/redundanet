package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// Seats is the book of the seats this device lends (RFC 0005), as the
// commands change it. The book holds no key that makes a seat: the
// command line makes seats with the phrase and gives them to it.
type Seats interface {
	Err() error
	List() []seat.Status
	Add(seats []*seat.Seat) error
	Lend(ctx context.Context, name string, buckets []string, count int) (*seat.Lending, error)
	LendReadOnly(ctx context.Context, name string, buckets []string, count int) (*seat.Lending, error)
	End(name string) ([]identity.Key, error)
	Revoked(seats []identity.Key) (int, error)
}

// SeatStatus is a seat as `redundanet seats` lists it: nothing in it
// makes a device be the seat.
type SeatStatus struct {
	Device  string   `json:"device"`
	State   string   `json:"state"`
	Name    string   `json:"name,omitempty"`
	Buckets []string `json:"buckets,omitempty"`
	// ReadOnly says the seat was lent to read its buckets, and changes
	// nothing in them.
	ReadOnly bool      `json:"read_only,omitempty"`
	Made     time.Time `json:"made"`
	Lent     time.Time `json:"lent,omitzero"`
	Ended    time.Time `json:"ended,omitzero"`
}

// SeatsList is the book.
type SeatsList struct {
	Seats []SeatStatus `json:"seats"`
	// Error is why the book did not read: then no seat is lent, and the
	// commands that change it are refused.
	Error string `json:"error,omitempty"`
}

// SeatsLent is the answer to lending: the seats of the name, each with
// the text that makes a device be it.
type SeatsLent struct {
	Name    string   `json:"name"`
	Buckets []string `json:"buckets"`
	Seats   []string `json:"seats"`
	Texts   []string `json:"texts"`
	// ReadOnly says the seats read the buckets and change nothing in them.
	ReadOnly bool `json:"read_only,omitempty"`
	// Again says the name was lent before, and these are the same seats.
	Again bool `json:"again"`
}

// SeatsEnded is the answer to ending a name, and to taking revoked seats
// out of the book: the seats, by their keys.
type SeatsEnded struct {
	Seats []string `json:"seats"`
}

// The requests about seats are the command line's alone. A page that is
// open has a session, and a seat's text is what makes a device be the
// seat: it is given to whoever signs with the token of the data
// directory, which is whoever may read the book itself, and to no
// session of a browser.
func (s *Server) needSeats(w http.ResponseWriter, r *http.Request) Seats {
	if !s.auth.bearer(r) {
		http.Error(w, "the seats are the command line's: redundanet seats", http.StatusForbidden)
		return nil
	}
	rt := s.rt()
	if rt != nil && rt.Seats == nil && s.keyless() {
		http.Error(w, noKeyHere, http.StatusNotImplemented)
		return nil
	}
	if rt == nil || rt.Seats == nil {
		http.Error(w, "this device keeps no seats: it has no identity yet, or its certificate is a seat's", http.StatusNotImplemented)
		return nil
	}
	return rt.Seats
}

// seatsInput reads a request about seats. A body that does not read is
// said without a word of it: it may hold a seat.
func seatsInput(w http.ResponseWriter, r *http.Request, in any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(in); err != nil {
		http.Error(w, "bad request: the body does not read", http.StatusBadRequest)
		return false
	}
	return true
}

func keyStrings(keys []identity.Key) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.String()
	}
	return out
}

func (s *Server) apiSeats(w http.ResponseWriter, r *http.Request) {
	b := s.needSeats(w, r)
	if b == nil {
		return
	}
	out := SeatsList{Seats: []SeatStatus{}}
	if err := b.Err(); err != nil {
		out.Error = err.Error()
	}
	for _, st := range b.List() {
		out.Seats = append(out.Seats, SeatStatus{Device: st.Device.String(), State: st.State, Name: st.Name, Buckets: st.Buckets, ReadOnly: st.ReadOnly, Made: st.Made, Lent: st.Lent, Ended: st.Ended})
	}
	writeJSON(w, out)
}

func (s *Server) apiSeatsAdd(w http.ResponseWriter, r *http.Request) {
	b := s.needSeats(w, r)
	if b == nil {
		return
	}
	var in struct {
		Texts []string `json:"texts"`
	}
	if !seatsInput(w, r, &in) {
		return
	}
	if len(in.Texts) > seat.MaxSeats {
		http.Error(w, "too many seats at once", http.StatusBadRequest)
		return
	}
	seats := make([]*seat.Seat, 0, len(in.Texts))
	for _, t := range in.Texts {
		st, err := seat.Parse(t)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		seats = append(seats, st)
	}
	if err := b.Add(seats); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, SeatsEnded{Seats: []string{}})
}

func (s *Server) apiSeatsLend(w http.ResponseWriter, r *http.Request) { s.seatsLend(w, r, false) }

// apiSeatsLendReadOnly lends seats that read their buckets and change
// nothing in them. It is a request of its own, and not a word in the
// body of the other: an agent from before it reads no such word, and
// would have lent the seats to read, write and delete. Such an agent has
// no such request, and lends nothing.
func (s *Server) apiSeatsLendReadOnly(w http.ResponseWriter, r *http.Request) {
	s.seatsLend(w, r, true)
}

func (s *Server) seatsLend(w http.ResponseWriter, r *http.Request, readOnly bool) {
	b := s.needSeats(w, r)
	if b == nil {
		return
	}
	var in struct {
		Name    string   `json:"name"`
		Buckets []string `json:"buckets"`
		Count   int      `json:"count"`
	}
	if !seatsInput(w, r, &in) {
		return
	}
	lend := b.Lend
	if readOnly {
		lend = b.LendReadOnly
	}
	l, err := lend(r.Context(), in.Name, in.Buckets, in.Count)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// The answer is not to be kept by anything between the two ends.
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, SeatsLent{Name: l.Name, Buckets: l.Buckets, Seats: keyStrings(l.Seats), Texts: l.Texts, ReadOnly: l.ReadOnly, Again: l.Again})
}

func (s *Server) apiSeatsEnd(w http.ResponseWriter, r *http.Request) {
	b := s.needSeats(w, r)
	if b == nil {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if !seatsInput(w, r, &in) {
		return
	}
	ended, err := b.End(in.Name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, SeatsEnded{Seats: keyStrings(ended)})
}

// apiSeatsRevoked takes out of the book the seats whose revocation the
// network was handed. It signs and checks nothing: a seat taken out by
// mistake is one seat fewer to lend, and the revocation is what counts.
func (s *Server) apiSeatsRevoked(w http.ResponseWriter, r *http.Request) {
	b := s.needSeats(w, r)
	if b == nil {
		return
	}
	var in struct {
		Seats []string `json:"seats"`
	}
	if !seatsInput(w, r, &in) {
		return
	}
	var keys []identity.Key
	for _, k := range in.Seats {
		key, err := identity.ParseKey(k)
		if err != nil {
			http.Error(w, "a seat is named by its device key", http.StatusBadRequest)
			return
		}
		keys = append(keys, key)
	}
	if _, err := b.Revoked(keys); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, SeatsEnded{Seats: keyStrings(keys)})
}

// Seats lists the book of the seats this device lends.
func (c *Client) Seats(ctx context.Context) (*SeatsList, error) {
	var out SeatsList
	return &out, c.do(ctx, http.MethodGet, "/api/seats", &out)
}

// SeatsAdd puts seats that were made with the phrase in the book.
func (c *Client) SeatsAdd(ctx context.Context, texts []string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/seats/add", map[string]any{"texts": texts}, nil)
}

// SeatsLend lends free seats under a name, with buckets this device
// keeps, or answers the seats the name has.
func (c *Client) SeatsLend(ctx context.Context, name string, buckets []string, count int) (*SeatsLent, error) {
	return c.seatsLend(ctx, name, buckets, count, false)
}

// SeatsLendReadOnly is SeatsLend for seats that read the buckets and
// change nothing in them. An agent from before that could be asked has
// no such request, and the error says so: none is lent.
func (c *Client) SeatsLendReadOnly(ctx context.Context, name string, buckets []string, count int) (*SeatsLent, error) {
	return c.seatsLend(ctx, name, buckets, count, true)
}

func (c *Client) seatsLend(ctx context.Context, name string, buckets []string, count int, readOnly bool) (*SeatsLent, error) {
	var out SeatsLent
	path := "/api/seats/lend"
	if readOnly {
		path = "/api/seats/lend-read-only"
	}
	err := c.doJSON(ctx, http.MethodPost, path, map[string]any{"name": name, "buckets": buckets, "count": count}, &out)
	switch {
	case err != nil && readOnly && unknown(err):
		return nil, errors.New("the running agent is older than this command, and lends no seat that only reads: none was lent. Restarting the service brings the agent this command is")
	case err != nil:
		return nil, err
	case out.ReadOnly != readOnly:
		// Not an answer this agent's book gives.
		return nil, errors.New("the agent answered seats lent in another way than was asked: redundanet seats lists them, and redundanet seats end ends them")
	}
	return &out, nil
}

// SeatsEnd ends the seats lent under a name.
func (c *Client) SeatsEnd(ctx context.Context, name string) (*SeatsEnded, error) {
	var out SeatsEnded
	return &out, c.doJSON(ctx, http.MethodPost, "/api/seats/end", map[string]any{"name": name}, &out)
}

// SeatsRevoked takes seats out of the book once the network was handed
// their revocation.
func (c *Client) SeatsRevoked(ctx context.Context, seats []string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/seats/revoked", map[string]any{"seats": seats}, nil)
}
