package issuer

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// ---- a made-up cluster ----

var (
	rsaOnce sync.Once
	rsaKey  *rsa.PrivateKey
)

// clusterRSA is one RSA key for every test: making one takes a while.
func clusterRSA(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	rsaOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		rsaKey = k
	})
	return rsaKey
}

func enc(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// published is a public key as a cluster publishes it.
func published(t *testing.T, kid string, pub crypto.PublicKey) map[string]string {
	t.Helper()
	switch k := pub.(type) {
	case *rsa.PublicKey:
		return map[string]string{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid, "n": enc(k.N.Bytes()), "e": enc(big.NewInt(int64(k.E)).Bytes())}
	case *ecdsa.PublicKey:
		raw, err := k.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		size := (len(raw) - 1) / 2
		return map[string]string{"kty": "EC", "use": "sig", "kid": kid, "crv": k.Curve.Params().Name, "x": enc(raw[1 : 1+size]), "y": enc(raw[1+size:])}
	}
	t.Fatalf("no such key: %T", pub)
	return nil
}

// mint signs a token as a cluster does.
func mint(t *testing.T, alg, kid string, key crypto.Signer, claims map[string]any) []byte {
	t.Helper()
	head, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid})
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	signed := enc(head) + "." + enc(body)
	var sig []byte
	switch k := key.(type) {
	case *rsa.PrivateKey:
		h := sha256.Sum256([]byte(signed))
		if sig, err = rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, h[:]); err != nil {
			t.Fatal(err)
		}
	case *ecdsa.PrivateKey:
		var h []byte
		switch k.Curve {
		case elliptic.P256():
			s := sha256.Sum256([]byte(signed))
			h = s[:]
		case elliptic.P384():
			s := sha512.Sum384([]byte(signed))
			h = s[:]
		default:
			s := sha512.Sum512([]byte(signed))
			h = s[:]
		}
		r, s, err := ecdsa.Sign(rand.Reader, k, h)
		if err != nil {
			t.Fatal(err)
		}
		size := (k.Curve.Params().BitSize + 7) / 8
		sig = make([]byte, 2*size)
		r.FillBytes(sig[:size])
		s.FillBytes(sig[size:])
	}
	return []byte(signed + "." + enc(sig))
}

type madePod struct {
	uid      string
	labels   map[string]string
	deleting bool
	phase    string
}

// made is a cluster that publishes its keys and answers for its pods.
type made struct {
	t   *testing.T
	srv *httptest.Server
	key *rsa.PrivateKey

	mu        sync.Mutex
	keys      []map[string]string
	pods      map[string]*madePod // by namespace/name
	account   string              // the token an account must show
	keysAsked int
	podsAsked []string
	keysSay   int
	podsSay   int
	podBody   string
}

func newMade(t *testing.T) *made {
	t.Helper()
	m := &made{t: t, key: clusterRSA(t), pods: map[string]*madePod{}, account: "the-issuers-own-token"}
	m.keys = []map[string]string{published(t, "k1", &m.key.PublicKey)}
	mux := http.NewServeMux()
	mux.HandleFunc("/openid/v1/jwks", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.keysAsked++
		if r.Header.Get("Authorization") != "Bearer "+m.account {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if m.keysSay != 0 {
			w.WriteHeader(m.keysSay)
			return
		}
		w.Header().Set("Content-Type", "application/jwk-set+json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": m.keys})
	})
	mux.HandleFunc("/api/v1/namespaces/", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.podsAsked = append(m.podsAsked, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer "+m.account {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if m.podsSay != 0 {
			w.WriteHeader(m.podsSay)
			return
		}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/"), "/")
		if r.Method != http.MethodGet || len(parts) != 3 || parts[1] != "pods" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		p := m.pods[parts[0]+"/"+parts[2]]
		if p == nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"kind":"Status","code":404}`))
			return
		}
		if m.podBody != "" {
			_, _ = w.Write([]byte(m.podBody))
			return
		}
		meta := map[string]any{"name": parts[2], "namespace": parts[0], "uid": p.uid, "labels": p.labels,
			"managedFields": []string{"a cluster says a great deal more than is read"}}
		if p.deleting {
			meta["deletionTimestamp"] = "2026-12-29T10:00:00Z"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Pod", "metadata": meta, "status": map[string]string{"phase": p.phase}})
	})
	m.srv = httptest.NewTLSServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func (m *made) roots() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(m.srv.Certificate())
	return p
}

// pod makes a pod that asks for a seat, and gives its uid.
func (m *made) pod(ns, name string) *madePod {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := &madePod{uid: fmt.Sprintf("uid-%s-%d", name, len(m.pods)), labels: map[string]string{SeatLabel: "wanted", "app": "x"}, phase: "Running"}
	m.pods[ns+"/"+name] = p
	return p
}

func (m *made) asked() (keys, pods int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.keysAsked, len(m.podsAsked)
}

// claims is what a cluster says in a token it makes for a pod.
func claims(aud string, ns, name, uid string, now time.Time) map[string]any {
	return map[string]any{
		"aud": []string{aud}, "iss": "https://kubernetes.default.svc.cluster.local",
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(10 * time.Minute).Unix(),
		"sub": "system:serviceaccount:" + ns + ":default",
		"kubernetes.io": map[string]any{
			"namespace":      ns,
			"pod":            map[string]string{"name": name, "uid": uid},
			"serviceaccount": map[string]string{"name": "default", "uid": "sa-uid"},
		},
	}
}

// clusterRig is an issuer in the namespace "backup" of a made-up
// cluster.
type clusterRig struct {
	*rig
	m   *made
	c   *Cluster
	aud string
}

func newClusterRig(t *testing.T) *clusterRig {
	t.Helper()
	cr := &clusterRig{m: newMade(t)}
	cr.rig = newRig(t, 24, func(cfg *Config) {
		c, err := NewCluster(ClusterConfig{API: cr.m.srv.URL, Roots: cr.m.roots(), Namespace: "backup", Issuer: cfg.Issuer.Key(), Now: cfg.Now, Log: cfg.Log,
			Token: func() (string, error) {
				cr.m.mu.Lock()
				defer cr.m.mu.Unlock()
				return cr.m.account, nil
			}})
		if err != nil {
			t.Fatal(err)
		}
		cr.c, cr.aud = c, Audience(cfg.Issuer.Key())
		cfg.May = c.May
	})
	return cr
}

// token is the token of a pod of the namespace, as the cluster makes it
// for this issuer.
func (cr *clusterRig) token(name string, p *madePod) []byte {
	return mint(cr.t, "RS256", "k1", cr.m.key, claims(cr.aud, "backup", name, p.uid, cr.clock()))
}

// A pod of the issuer's namespace that carries the label shows the
// token the cluster made for it and for this issuer, and is given a
// seat for the key it proved. Asked again, it is given one that ends
// later, for the same key. The same token shown with a second key is
// given nothing, and the pod's own key is still given its seat.
func TestAPodOfTheClusterIsGivenASeat(t *testing.T) {
	cr := newClusterRig(t)
	p := cr.m.pod("backup", "velero-7c9")
	tok := cr.token("velero-7c9", p)
	dev := newKey(t)
	first, err := cr.ask(dev, tok)
	if err != nil {
		t.Fatal(err)
	}
	if c := first.Certificate.Certificate; c.Device != dev.ID() || !c.EndsAt.Equal(cr.clock().Add(24*time.Hour)) {
		t.Fatalf("the seat is for %s and ends %s", c.Device.Short(), c.EndsAt)
	}
	if got := cr.logged("a seat was signed"); !strings.Contains(got, "asked_as=velero-7c9/"+p.uid) {
		t.Errorf("the log does not say which pod was given the seat: %q", got)
	}
	cr.forward(12 * time.Hour)
	again, err := cr.ask(dev, cr.token("velero-7c9", p))
	if err != nil {
		t.Fatalf("asked again at half of the seat's life: %v", err)
	}
	if !again.Certificate.Certificate.EndsAt.After(first.Certificate.Certificate.EndsAt) || again.Certificate.Certificate.Device != dev.ID() {
		t.Fatal("the second seat does not end later for the same key")
	}
	thief := newKey(t)
	if _, err := cr.ask(thief, cr.token("velero-7c9", p)); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "another key") {
		t.Fatalf("the pod's token shown with a second key: %v", err)
	}
	if _, err := cr.ask(dev, cr.token("velero-7c9", p)); err != nil {
		t.Fatalf("the pod's own key after that: %v", err)
	}
	// A later pod of the same name is another pod, with a key of its own.
	later := cr.m.pod("backup", "velero-7c9")
	if _, err := cr.ask(thief, cr.token("velero-7c9", later)); err != nil {
		t.Fatalf("a later pod of the same name, with its own key: %v", err)
	}
	// The token of the pod that was replaced is good for nothing now.
	if _, err := cr.ask(dev, tok); !errors.Is(err, ErrRefused) {
		t.Fatalf("the token of a pod that was replaced: %v", err)
	}
	if strings.Contains(cr.log.String(), string(tok)) || strings.Contains(cr.log.String(), cr.m.account) {
		t.Error("the log holds a token")
	}
}

// What is no token of this cluster for this issuer and for a pod of its
// namespace that asks is given nothing, and each is told why.
func TestWhatIsGivenNoSeatInACluster(t *testing.T) {
	cr := newClusterRig(t)
	now := cr.clock()
	good := cr.m.pod("backup", "good")
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	with := func(name string, p *madePod, mod func(c map[string]any)) []byte {
		c := claims(cr.aud, "backup", name, p.uid, now)
		if mod != nil {
			mod(c)
		}
		return mint(t, "RS256", "k1", cr.m.key, c)
	}
	nolabel := cr.m.pod("backup", "nolabel")
	nolabel.labels = map[string]string{"app": "x", "redundanet.com/bucket": "b"}
	deleting := cr.m.pod("backup", "deleting")
	deleting.deleting = true
	done := cr.m.pod("backup", "done")
	done.phase = "Succeeded"
	failed := cr.m.pod("backup", "failed")
	failed.phase = "Failed"
	elsewhere := cr.m.pod("other", "elsewhere")
	gone := &madePod{uid: "uid-of-a-pod-that-is-gone"}
	replaced := &madePod{uid: "uid-of-the-pod-before"}

	// A token signed with the public key as if it were a secret, which
	// is what a reader that takes the token's word for the algorithm
	// accepts.
	head, _ := json.Marshal(map[string]string{"alg": "HS256", "kid": "k1"})
	body, _ := json.Marshal(claims(cr.aud, "backup", "good", good.uid, now))
	mac := hmac.New(sha256.New, x509.MarshalPKCS1PublicKey(&cr.m.key.PublicKey))
	mac.Write([]byte(enc(head) + "." + enc(body)))
	asSecret := []byte(enc(head) + "." + enc(body) + "." + enc(mac.Sum(nil)))
	none, _ := json.Marshal(map[string]string{"alg": "none"})
	unsigned := []byte(enc(none) + "." + enc(body) + ".")
	whole := cr.token("good", good)
	dot := strings.LastIndex(string(whole), ".")
	sig, err := b64(string(whole[dot+1:]))
	if err != nil {
		t.Fatal(err)
	}
	cut := []byte(string(whole[:dot+1]) + enc(sig[:len(sig)-1]))
	changed := []byte(strings.Replace(string(whole), ".", ".e", 1))

	cases := []struct {
		name  string
		token []byte
		why   error
		// reads says whether the cluster is asked for a pod.
		reads bool
	}{
		{"no token", nil, errNoToken, false},
		{"a text that is no token", []byte("not.a token"), errNotAToken, false},
		{"three parts that are no token", []byte("e30.e30.e30"), errNotAToken, false},
		{"more than a token", []byte(strings.Repeat("a", maxToken+1)), errNotAToken, false},
		{"a token with no signature", unsigned, errNotAToken, false},
		{"a token signed with the public key as a secret", asSecret, errNotAToken, false},
		{"a token another cluster signed", mint(t, "RS256", "k1", other, claims(cr.aud, "backup", "good", good.uid, now)), errUnknownToken, false},
		{"a token cut short", cut, errUnknownToken, false},
		{"a token whose claims were changed", changed, errUnknownToken, false},
		{"a token made for another issuer", with("good", good, func(c map[string]any) { c["aud"] = []string{Audience(newKey(t).ID())} }), errAudience, false},
		{"a token made for the cluster's own server", with("good", good, func(c map[string]any) { c["aud"] = []string{"https://kubernetes.default.svc.cluster.local"} }), errAudience, false},
		{"a token made for this issuer and for another", with("good", good, func(c map[string]any) { c["aud"] = []string{cr.aud, "another"} }), errAudience, false},
		{"a token with no audience", with("good", good, func(c map[string]any) { delete(c, "aud") }), errAudience, false},
		{"a token that has ended", with("good", good, func(c map[string]any) { c["exp"] = now.Unix() }), errUnknownToken, false},
		{"a token with no end", with("good", good, func(c map[string]any) { delete(c, "exp") }), errUnknownToken, false},
		{"a token of a later time", with("good", good, func(c map[string]any) { c["nbf"] = now.Add(time.Minute).Unix() }), errUnknownToken, false},
		{"a token of an account and of no pod", with("good", good, func(c map[string]any) {
			c["kubernetes.io"] = map[string]any{"namespace": "backup", "serviceaccount": map[string]string{"name": "default"}}
		}), errNoPod, false},
		{"a token whose pod has a name that is none", with("../../secrets/x", good, nil), errNoPod, false},
		{"a pod of another namespace", mint(t, "RS256", "k1", cr.m.key, claims(cr.aud, "other", "elsewhere", elsewhere.uid, now)), errNamespace, false},
		{"a pod that is gone", with("left", gone, nil), errGone, true},
		{"a pod that was replaced under its name", with("good", replaced, nil), errReplaced, true},
		{"a pod without the label", with("nolabel", nolabel, nil), errNoLabel, true},
		{"a pod that is being deleted", with("deleting", deleting, nil), errDeleting, true},
		{"a pod that ended well", with("done", done, nil), errEnded, true},
		{"a pod that failed", with("failed", failed, nil), errEnded, true},
	}
	dev := newKey(t)
	// The keys are read once, by a question that is answered.
	if _, err := cr.ask(dev, whole); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		_, before := cr.m.asked()
		_, err := cr.ask(newKey(t), tc.token)
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), tc.why.Error()) {
			t.Errorf("%s: %v, and it is refused with %q", tc.name, err, tc.why)
		}
		if _, after := cr.m.asked(); (after > before) != tc.reads {
			t.Errorf("%s: the cluster was asked for %d pods", tc.name, after-before)
		}
	}
	// A token with a time a little ahead is one of a server whose clock
	// is: it is taken.
	if _, err := cr.ask(dev, with("good", good, func(c map[string]any) { c["nbf"] = now.Add(20 * time.Second).Unix() })); err != nil {
		t.Errorf("a token of twenty seconds from now: %v", err)
	}
	if keys, _ := cr.m.asked(); keys != 1 {
		t.Errorf("the keys were read %d times, for tokens that name the key the issuer has", keys)
	}
	if _, err := cr.ask(dev, whole); err != nil {
		t.Fatalf("the pod that asks, after all of them: %v", err)
	}
	for _, p := range cr.m.podsAsked {
		if !strings.HasPrefix(p, "GET /api/v1/namespaces/backup/pods/") {
			t.Errorf("the cluster was asked %q: the issuer reads a pod of its own namespace and nothing else", p)
		}
	}
}

// A cluster signs with RSA or with a curve of NIST's, and the issuer
// reads each. A key that is too short, one that is not for signing and
// one that is no point of its curve are not keys a token is held to.
func TestTheKeysAClusterSignsWith(t *testing.T) {
	cr := newClusterRig(t)
	p := cr.m.pod("backup", "p")
	cl := func() map[string]any { return claims(cr.aud, "backup", "p", p.uid, cr.clock()) }
	short, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	notSign, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	enc256 := published(t, "enc", &notSign.PublicKey)
	enc256["use"] = "enc"
	off := published(t, "off", &notSign.PublicKey)
	off["y"] = off["x"]
	keys := []map[string]string{published(t, "k1", &cr.m.key.PublicKey), published(t, "short", &short.PublicKey), enc256, off,
		{"kty": "OKP", "crv": "Ed25519", "kid": "other", "x": enc(make([]byte, 32))}}
	curves := map[string]elliptic.Curve{"ES256": elliptic.P256(), "ES384": elliptic.P384(), "ES512": elliptic.P521()}
	ec := map[string]*ecdsa.PrivateKey{}
	for alg, curve := range curves {
		k, err := ecdsa.GenerateKey(curve, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		ec[alg] = k
		keys = append(keys, published(t, alg, &k.PublicKey))
	}
	cr.m.mu.Lock()
	cr.m.keys = keys
	cr.m.mu.Unlock()
	dev := newKey(t)
	for alg, k := range ec {
		if _, err := cr.ask(dev, mint(t, alg, alg, k, cl())); err != nil {
			t.Errorf("a token signed with %s: %v", alg, err)
		}
	}
	if _, err := cr.ask(dev, mint(t, "RS256", "k1", cr.m.key, cl())); err != nil {
		t.Errorf("a token signed with RSA: %v", err)
	}
	// The algorithm is held to the kind of the key the cluster
	// published under that name.
	for _, tc := range []struct {
		what string
		tok  []byte
	}{
		{"a key of 1024 bits", mint(t, "RS256", "short", short, cl())},
		{"a key that is not for signing", mint(t, "ES256", "enc", notSign, cl())},
		{"a key that is no point of its curve", mint(t, "ES256", "off", notSign, cl())},
		{"a curve under the name of the RSA key", mint(t, "ES256", "k1", ec["ES256"], cl())},
		{"one curve under the name of another", mint(t, "ES256", "ES384", ec["ES256"], cl())},
		{"RSA under the name of a curve", mint(t, "RS256", "ES256", cr.m.key, cl())},
	} {
		if _, err := cr.ask(newKey(t), tc.tok); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), errUnknownToken.Error()) {
			t.Errorf("%s: %v", tc.what, err)
		}
	}
}

// The keys are read again when a token names one the issuer does not
// have, which is a cluster that changed its key, and when they are an
// hour old; never more often than every few seconds, whatever a token
// says. While they cannot be read and the ones it has are old, nobody
// is given a seat.
func TestTheClustersKeysAreReadAgain(t *testing.T) {
	cr := newClusterRig(t)
	p := cr.m.pod("backup", "p")
	dev := newKey(t)
	if _, err := cr.ask(dev, cr.token("p", p)); err != nil {
		t.Fatal(err)
	}
	next, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	newTok := func() []byte { return mint(t, "ES256", "k2", next, claims(cr.aud, "backup", "p", p.uid, cr.clock())) }
	// A made-up name of a key, twenty times: the cluster is not asked
	// each time.
	for i := 0; i < 20; i++ {
		if _, err := cr.ask(dev, mint(t, "ES256", fmt.Sprintf("made-up-%d", i), next, claims(cr.aud, "backup", "p", p.uid, cr.clock()))); !errors.Is(err, ErrRefused) {
			t.Fatal(err)
		}
	}
	if keys, _ := cr.m.asked(); keys != 1 {
		t.Fatalf("the keys were read %d times within a few seconds", keys)
	}
	// The cluster signs with a new key.
	cr.m.mu.Lock()
	cr.m.keys = append(cr.m.keys, published(t, "k2", &next.PublicKey))
	cr.m.mu.Unlock()
	cr.forward(keysAgain + time.Second)
	if _, err := cr.ask(dev, newTok()); err != nil {
		t.Fatalf("a token signed with the cluster's new key: %v", err)
	}
	if keys, _ := cr.m.asked(); keys != 2 {
		t.Fatalf("the keys were read %d times", keys)
	}
	if _, err := cr.ask(dev, cr.token("p", p)); err != nil {
		t.Fatalf("a token signed with the key before: %v", err)
	}
	// An hour on they are read again, and the key the cluster took out
	// is no key any more.
	cr.m.mu.Lock()
	cr.m.keys = cr.m.keys[1:]
	cr.m.mu.Unlock()
	cr.forward(keysGoodFor + time.Second)
	if _, err := cr.ask(dev, newTok()); err != nil {
		t.Fatal(err)
	}
	if keys, _ := cr.m.asked(); keys != 3 {
		t.Fatalf("the keys were read %d times after an hour", keys)
	}
	cr.forward(keysAgain + time.Second)
	if _, err := cr.ask(dev, cr.token("p", p)); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), errUnknownToken.Error()) {
		t.Fatalf("a token signed with a key the cluster took out: %v", err)
	}
	// The cluster does not answer for its keys, and the ones the issuer
	// has are old.
	cr.m.mu.Lock()
	cr.m.keysSay = http.StatusServiceUnavailable
	cr.m.mu.Unlock()
	cr.forward(keysGoodFor + time.Second)
	if _, err := cr.ask(dev, newTok()); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), errCluster.Error()) {
		t.Fatalf("with keys that are old and a cluster that does not answer: %v", err)
	}
	if !strings.Contains(cr.logged("were not read"), "503") {
		t.Error("the log does not say that the keys were not read")
	}
	cr.m.mu.Lock()
	cr.m.keysSay = 0
	cr.m.mu.Unlock()
	cr.forward(keysAgain + time.Second)
	if _, err := cr.ask(dev, newTok()); err != nil {
		t.Fatalf("once the cluster answers again: %v", err)
	}
}

// The issuer asks its cluster as its own account, with the token of the
// moment, and a cluster that does not let it read a pod, or answers
// with something that is no pod, has nobody given a seat.
func TestTheIssuerAsksAsItsAccount(t *testing.T) {
	cr := newClusterRig(t)
	p := cr.m.pod("backup", "p")
	dev := newKey(t)
	if _, err := cr.ask(dev, cr.token("p", p)); err != nil {
		t.Fatal(err)
	}
	// The cluster wrote the account another token.
	cr.m.mu.Lock()
	cr.m.account = "the-token-after"
	cr.m.mu.Unlock()
	if _, err := cr.ask(dev, cr.token("p", p)); err != nil {
		t.Fatalf("with the account's next token: %v", err)
	}
	for _, tc := range []struct {
		what string
		set  func()
	}{
		{"a cluster that does not let the issuer read pods", func() { cr.m.podsSay = http.StatusForbidden }},
		{"a cluster that says it failed", func() { cr.m.podsSay = http.StatusInternalServerError }},
		{"an answer that sends the issuer elsewhere", func() { cr.m.podsSay = http.StatusTemporaryRedirect }},
		{"an answer that is no pod", func() { cr.m.podsSay = 0; cr.m.podBody = "<html>" }},
		{"an answer that is another pod", func() {
			cr.m.podBody = `{"metadata":{"name":"q","namespace":"backup","uid":"` + p.uid + `","labels":{"` + SeatLabel + `":"wanted"}},"status":{"phase":"Running"}}`
		}},
		{"an answer that is a pod of another namespace", func() {
			cr.m.podBody = `{"metadata":{"name":"p","namespace":"other","uid":"` + p.uid + `","labels":{"` + SeatLabel + `":"wanted"}},"status":{"phase":"Running"}}`
		}},
	} {
		cr.m.mu.Lock()
		tc.set()
		cr.m.mu.Unlock()
		if _, err := cr.ask(dev, cr.token("p", p)); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), errCluster.Error()) {
			t.Errorf("%s: %v", tc.what, err)
		}
	}
	if !strings.Contains(cr.logged("a pod was not read"), "status=403") {
		t.Error("the log does not say that the cluster refused the issuer a pod")
	}
	cr.m.mu.Lock()
	cr.m.podBody = ""
	cr.m.mu.Unlock()
	if _, err := cr.ask(dev, cr.token("p", p)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cr.log.String(), "the-token-after") || strings.Contains(cr.log.String(), "the-issuers-own-token") {
		t.Error("the log holds the account's token")
	}
}

// An issuer its cluster gives no keys says so at its start.
func TestAClusterThatGivesNoKeys(t *testing.T) {
	cr := newClusterRig(t)
	if err := cr.c.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, say := range []int{http.StatusForbidden, http.StatusNotFound} {
		cr.m.mu.Lock()
		cr.m.keysSay = say
		cr.m.mu.Unlock()
		if err := cr.c.Ready(context.Background()); err == nil || !strings.Contains(err.Error(), "/openid/v1/jwks") || !strings.Contains(err.Error(), fmt.Sprint(say)) {
			t.Errorf("a cluster that answers %d for its keys: %v", say, err)
		}
	}
	cr.m.mu.Lock()
	cr.m.keysSay = 0
	cr.m.keys = []map[string]string{{"kty": "oct", "k": "AAAA"}}
	cr.m.mu.Unlock()
	if err := cr.c.Ready(context.Background()); err == nil {
		t.Error("a cluster that publishes no key a token is signed with")
	}
}

// What says where the cluster is: the pod's environment and the folder
// of its account. The account's token is read at each use.
func TestTheClusterOfThePod(t *testing.T) {
	m := newMade(t)
	dir := t.TempDir()
	host, port, err := net.SplitHostPort(strings.TrimPrefix(m.srv.URL, "https://"))
	if err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		return map[string]string{"KUBERNETES_SERVICE_HOST": host, "KUBERNETES_SERVICE_PORT": port}[k]
	}
	key := newKey(t).ID()
	lg := slog.New(slog.NewTextHandler(&lockedBuf{}, nil))
	if _, err := InCluster(key, dir, func(string) string { return "" }, lg); err == nil || !strings.Contains(err.Error(), "KUBERNETES_SERVICE_HOST") {
		t.Fatalf("outside a cluster: %v", err)
	}
	if _, err := InCluster(key, dir, env, lg); err == nil {
		t.Fatal("a pod with no account")
	}
	write := func(name, what string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(what), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("ca.crt", "no certificate")
	write("namespace", "backup\n")
	if _, err := InCluster(key, dir, env, lg); err == nil {
		t.Fatal("an authority that holds no certificate")
	}
	ca := "-----BEGIN CERTIFICATE-----\n" + base64.StdEncoding.EncodeToString(m.srv.Certificate().Raw) + "\n-----END CERTIFICATE-----\n"
	write("ca.crt", ca)
	c, err := InCluster(key, dir, env, lg)
	if err != nil {
		t.Fatal(err)
	}
	if c.Namespace() != "backup" {
		t.Fatalf("the namespace is %q", c.Namespace())
	}
	if err := c.Ready(context.Background()); err == nil {
		t.Fatal("an account with no token file was answered")
	}
	write("token", m.account+"\n")
	c.mu.Lock()
	c.tried = time.Time{}
	c.mu.Unlock()
	if err := c.Ready(context.Background()); err != nil {
		t.Fatalf("with the account's token: %v", err)
	}
	m.mu.Lock()
	m.account = "the-token-after"
	m.mu.Unlock()
	write("token", "the-token-after")
	if err := c.Ready(context.Background()); err != nil {
		t.Fatalf("with the token the cluster wrote next: %v", err)
	}
	write("token", strings.Repeat("a", maxToken+1))
	if err := c.Ready(context.Background()); err == nil {
		t.Fatal("a token file that holds more than a token was sent")
	}
	write("namespace", "Not A Namespace")
	if _, err := InCluster(key, dir, env, lg); err == nil {
		t.Fatal("a namespace that reads as none")
	}
	for _, api := range []string{"http://127.0.0.1:6443", "https://", "https://h:1/path", "https://h:1?x=1", "https://u:p@h:1", "h:1"} {
		if _, err := NewCluster(ClusterConfig{API: api, Roots: m.roots(), Namespace: "backup", Issuer: key, Token: func() (string, error) { return "", nil }}); err == nil {
			t.Errorf("a cluster at %q", api)
		}
	}
}

// With --local whoever reaches the port is given a seat, and the port
// is a loopback one. The answer holds that by itself too: a device
// whose address is not this machine's is given nothing.
func TestLocalAnswersThisMachineAlone(t *testing.T) {
	for addr, ok := range map[string]bool{"127.0.0.1:5000": true, "[::1]:5000": true, "127.9.9.9:1": true,
		"192.0.2.7:5000": false, "10.42.0.9:40000": false, "[2001:db8::1]:5000": false, "0.0.0.0:1": false, "pod.example:1": false} {
		host, port, _ := net.SplitHostPort(addr)
		var a net.Addr = &net.TCPAddr{IP: net.ParseIP(host), Port: len(port)}
		if net.ParseIP(host) == nil {
			a = named0(addr)
		}
		_, err := Local(context.Background(), Asker{Key: newKey(t).ID(), Addr: a}, nil)
		if ok != (err == nil) {
			t.Errorf("a device at %s: %v", addr, err)
		}
		if err != nil && !errors.Is(err, ErrNotThisMachine) {
			t.Errorf("a device at %s: %v", addr, err)
		}
	}
	if _, err := Local(context.Background(), Asker{Key: newKey(t).ID()}, nil); !errors.Is(err, ErrNotThisMachine) {
		t.Errorf("a device with no address: %v", err)
	}
}

type named0 string

func (n named0) Network() string { return "tcp" }
func (n named0) String() string  { return string(n) }

// A name is held to its first key for as long as the server runs and
// has room. When it holds as many names as it remembers, it forgets
// those whose last seat has ended, and a name that still cannot be
// remembered is given no seat.
func TestTheNamesAnIssuerRemembers(t *testing.T) {
	r := newRig(t, 2, nil)
	r.srv.maxNames = 3
	r.may = func(_ Asker, token []byte) (string, error) { return string(token), nil }
	keys := map[string]*identity.DeviceKey{}
	ask := func(name string) error {
		if keys[name] == nil {
			keys[name] = newKey(t)
		}
		_, err := r.ask(keys[name], []byte(name))
		return err
	}
	for _, n := range []string{"a", "b", "c"} {
		if err := ask(n); err != nil {
			t.Fatal(err)
		}
	}
	if err := ask("d"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a fourth name while three seats have not ended: %v", err)
	}
	// An hour on "a" asks again, at half of its seat's life. Two hours
	// on the seats of "b" and "c" have ended, and they did not ask.
	r.forward(time.Hour)
	if err := ask("a"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ask(newKey(t), []byte("b")); !errors.Is(err, ErrRefused) {
		t.Fatalf("another key under a name whose seat has not ended: %v", err)
	}
	r.forward(time.Hour + time.Second)
	if err := ask("d"); err != nil {
		t.Fatalf("a new name once two seats have ended: %v", err)
	}
	if _, err := r.ask(newKey(t), []byte("a")); !errors.Is(err, ErrRefused) {
		t.Fatalf("another key under the name that asked again: %v", err)
	}
	r.srv.mu.Lock()
	n := len(r.srv.names)
	_, a := r.srv.names["a"]
	_, d := r.srv.names["d"]
	r.srv.mu.Unlock()
	if n != 2 || !a || !d {
		t.Fatalf("the server remembers %d names", n)
	}
}
