package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/issuer"
)

// madeCluster is a cluster that publishes one key and has one pod.
type madeCluster struct {
	t   *testing.T
	srv *httptest.Server
	key *ecdsa.PrivateKey

	mu      sync.Mutex
	labels  map[string]string
	noKeys  bool
	account string
}

func newMadeCluster(t *testing.T) *madeCluster {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	m := &madeCluster{t: t, key: key, labels: map[string]string{issuer.SeatLabel: "wanted"}, account: "the-issuers-account"}
	raw, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	b := base64.RawURLEncoding.EncodeToString
	mux := http.NewServeMux()
	mux.HandleFunc("/openid/v1/jwks", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.noKeys || r.Header.Get("Authorization") != "Bearer "+m.account {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "EC", "crv": "P-256", "kid": "k", "x": b(raw[1:33]), "y": b(raw[33:])}}})
	})
	mux.HandleFunc("/api/v1/namespaces/backup/pods/program-1", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+m.account {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"metadata": map[string]any{"name": "program-1", "namespace": "backup", "uid": "uid-1", "labels": m.labels},
			"status":   map[string]string{"phase": "Running"}})
	})
	m.srv = httptest.NewTLSServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

// token is the pod's token, made for an audience.
func (m *madeCluster) token(aud string) []byte {
	m.t.Helper()
	b := base64.RawURLEncoding.EncodeToString
	head, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": "k"})
	body, _ := json.Marshal(map[string]any{
		"aud": []string{aud}, "exp": time.Now().Add(10 * time.Minute).Unix(), "nbf": time.Now().Unix(),
		"kubernetes.io": map[string]any{"namespace": "backup", "pod": map[string]string{"name": "program-1", "uid": "uid-1"}}})
	signed := b(head) + "." + b(body)
	h := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, m.key, h[:])
	if err != nil {
		m.t.Fatal(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return []byte(signed + "." + b(sig))
}

// use has the issuer command find this cluster as the cluster of its
// pod.
func (m *madeCluster) use(t *testing.T) {
	t.Helper()
	old := issuerCluster
	issuerCluster = func(key identity.Key, lg *slog.Logger) (*issuer.Cluster, error) {
		roots := x509.NewCertPool()
		roots.AddCert(m.srv.Certificate())
		return issuer.NewCluster(issuer.ClusterConfig{API: m.srv.URL, Roots: roots, Namespace: "backup", Issuer: key, Log: lg,
			Token: func() (string, error) { return m.account, nil }})
	}
	t.Cleanup(func() { issuerCluster = old })
}

// In a cluster the issuer is told so, and a pod of its namespace that
// carries the label is given a seat for the token the cluster made for
// it and for this issuer. Whoever reaches the port without one is given
// nothing: that is what lets the issuer listen on the pod's address.
func TestTheIssuerCommandInACluster(t *testing.T) {
	r := newSeatsRig(t)
	is, file := appointed(t, r, "clusterseven")

	// Outside a cluster it does not start.
	old := issuerCluster
	issuerCluster = func(key identity.Key, lg *slog.Logger) (*issuer.Cluster, error) {
		return issuer.InCluster(key, t.TempDir(), func(string) string { return "" }, lg)
	}
	if err := runIssuer([]string{"--file", file, "--listen", "127.0.0.1:0", "--kubernetes"}); err == nil || !strings.Contains(err.Error(), "KUBERNETES_SERVICE_HOST") {
		t.Fatalf("outside a cluster: %v", err)
	}
	issuerCluster = old

	m := newMadeCluster(t)
	m.use(t)
	// A cluster that gives the issuer no keys: it says so at its start.
	m.mu.Lock()
	m.noKeys = true
	m.mu.Unlock()
	if err := runIssuer([]string{"--file", file, "--listen", "127.0.0.1:0", "--kubernetes"}); err == nil || !strings.Contains(err.Error(), "/openid/v1/jwks") {
		t.Fatalf("a cluster that gives no keys: %v", err)
	}
	m.mu.Lock()
	m.noKeys = false
	m.mu.Unlock()

	// It listens on an address that is not a loopback one, which the
	// issuer of one machine refuses.
	addr := startIssuer(t, file, ":0", "--kubernetes")
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	addr = net.JoinHostPort("127.0.0.1", port)
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	ask := func(k *identity.DeviceKey, token []byte) error {
		_, err := issuer.Ask(context.Background(), addr, is.Key(), k, token, time.Now())
		return err
	}
	if err := ask(dev, nil); !errors.Is(err, issuer.ErrRefused) || !strings.Contains(err.Error(), "no token") {
		t.Fatalf("whoever reaches the port with no token: %v", err)
	}
	if err := ask(dev, m.token("https://kubernetes.default.svc")); !errors.Is(err, issuer.ErrRefused) {
		t.Fatalf("a token made for the cluster's own server: %v", err)
	}
	tok := m.token(issuer.Audience(is.Key()))
	if err := ask(dev, tok); err != nil {
		t.Fatalf("the pod's token for this issuer: %v", err)
	}
	other, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := ask(other, tok); !errors.Is(err, issuer.ErrRefused) || !strings.Contains(err.Error(), "another key") {
		t.Fatalf("the pod's token with a second key: %v", err)
	}
	m.mu.Lock()
	m.labels = map[string]string{"app": "program"}
	m.mu.Unlock()
	if err := ask(dev, tok); !errors.Is(err, issuer.ErrRefused) || !strings.Contains(err.Error(), issuer.SeatLabel) {
		t.Fatalf("a pod that no longer carries the label: %v", err)
	}
}
