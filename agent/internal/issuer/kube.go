package issuer

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// A cluster, as an issuer that runs in one of its pods asks it (RFC
// 0007, "What a pod asks"). A pod shows a token the cluster made for it
// and for this issuer. The issuer checks the token against the keys the
// cluster signs its tokens with, reads which pod it names, and reads
// that pod: it is in the issuer's own namespace, it is the same pod and
// not a later one of its name, it carries the label that asks for a
// seat, it is not being deleted and it has not ended.
//
// The issuer checks the token itself, so its account in the cluster has
// one right: to read the pods of its namespace. The keys are read at an
// address every account of a cluster reads. It reads no Secret, runs
// nothing in a pod and deletes none.

// SeatLabel is the label a pod asks for a seat with. The policies that
// add the agent to a pod give it, and it is what the issuer reads.
const SeatLabel = "redundanet.com/seat"

// Audience is what a pod's token is made for. It names the issuer by
// its key, so that a token made for anything else is none here, and a
// token made for this issuer is none anywhere else.
func Audience(issuer identity.Key) string { return "redundanet-issuer:" + issuer.String() }

// What the cluster is asked is bounded: the time of one answer, the
// size of the keys and of a pod, and how often the keys are read again.
// They are variables for the tests alone.
var (
	clusterTime = 10 * time.Second
	keysGoodFor = time.Hour
	keysAgain   = 10 * time.Second
)

const (
	maxKeys     = 1 << 20
	maxPod      = 8 << 20
	maxToken    = 8 << 10
	notYetSlack = 30 * time.Second
)

// What a pod is told when it is given no seat. Nothing in them is a
// secret, and nothing says more than the pod knows of itself.
var (
	errNoToken      = errors.New("the question carries no token: in a cluster a pod shows the token the cluster made for it and for this issuer (--seat-token)")
	errNotAToken    = errors.New("what the question carries is not a token of a cluster")
	errUnknownToken = errors.New("the cluster did not sign this token, or signed it for another time")
	errAudience     = errors.New("the token was not made for this issuer")
	errNoPod        = errors.New("the token names no pod")
	errNamespace    = errors.New("the pod is of another namespace than the issuer's")
	errGone         = errors.New("the pod the token names is gone")
	errReplaced     = errors.New("the pod is not the one the token was made for: another has its name")
	errNoLabel      = errors.New("the pod does not carry the label " + SeatLabel)
	errDeleting     = errors.New("the pod is being deleted")
	errEnded        = errors.New("the pod has ended")
	errCluster      = errors.New("the issuer could not ask its cluster: ask again")
)

// ClusterConfig makes a Cluster.
type ClusterConfig struct {
	// API is the address of the cluster's own server, https://HOST:PORT,
	// and Roots what its certificate is held to.
	API   string
	Roots *x509.CertPool
	// Token gives the issuer's own token for that server. It is asked
	// at each use: the cluster writes another as it goes.
	Token func() (string, error)
	// Namespace is the issuer's own, and the only one a pod is read in.
	Namespace string
	// Issuer is the key the tokens are made for (Audience).
	Issuer identity.Key
	Log    *slog.Logger
	Now    func() time.Time
}

// Cluster is a Kubernetes cluster as an issuer asks it.
type Cluster struct {
	api       string
	namespace string
	audience  string
	token     func() (string, error)
	client    *http.Client
	log       *slog.Logger
	now       func() time.Time

	// One asking for the keys at a time.
	asking sync.Mutex

	mu      sync.Mutex
	keys    []clusterKey
	fetched time.Time // when keys were read
	tried   time.Time // when they were last asked for, whatever came of it
}

type clusterKey struct {
	kid string
	pub crypto.PublicKey
}

var (
	podName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)
	podUID  = regexp.MustCompile(`^[0-9A-Za-z-]{1,64}$`)
	nsName  = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

// NewCluster makes a cluster from what says where it is.
func NewCluster(cfg ClusterConfig) (*Cluster, error) {
	u, err := url.Parse(cfg.API)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil {
		return nil, errors.New("issuer: the cluster's address is https://HOST:PORT and nothing else")
	}
	if cfg.Roots == nil || cfg.Token == nil {
		return nil, errors.New("issuer: the cluster's certificate has nothing to be held to, or the issuer has no token for it")
	}
	if !nsName.MatchString(cfg.Namespace) {
		return nil, errors.New("issuer: the issuer's namespace does not read as one")
	}
	if cfg.Issuer.IsZero() {
		return nil, errors.New("issuer: no key the tokens are made for")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	tr := &http.Transport{
		// The cluster's server is asked directly: a proxy of the
		// environment is not for it.
		Proxy:                 nil,
		TLSClientConfig:       &tls.Config{RootCAs: cfg.Roots, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: clusterTime,
		MaxIdleConns:          4,
		IdleConnTimeout:       time.Minute,
		ForceAttemptHTTP2:     true,
	}
	return &Cluster{
		api: "https://" + u.Host, namespace: cfg.Namespace, audience: Audience(cfg.Issuer), token: cfg.Token,
		log: cfg.Log.With("component", "issuer"), now: cfg.Now,
		client: &http.Client{Transport: tr, Timeout: clusterTime,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

// AccountDir is where a pod finds its account in the cluster.
const AccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"

// InCluster is the cluster of the pod this process runs in, from what a
// cluster gives every pod: the address of its server in the
// environment, and in dir the authority of its certificate, the
// namespace and the account's token.
func InCluster(issuer identity.Key, dir string, getenv func(string) string, lg *slog.Logger) (*Cluster, error) {
	host, port := getenv("KUBERNETES_SERVICE_HOST"), getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, errors.New("issuer: --kubernetes is for a pod of a cluster, and this process was told no cluster (KUBERNETES_SERVICE_HOST and KUBERNETES_SERVICE_PORT)")
	}
	ca, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if err != nil {
		return nil, fmt.Errorf("issuer: the cluster's authority does not read (%w): the issuer's pod mounts its account's token", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("issuer: the cluster's authority holds no certificate")
	}
	ns, err := os.ReadFile(filepath.Join(dir, "namespace"))
	if err != nil {
		return nil, fmt.Errorf("issuer: the issuer's namespace does not read: %w", err)
	}
	tokenPath := filepath.Join(dir, "token")
	return NewCluster(ClusterConfig{
		API: "https://" + net.JoinHostPort(host, port), Roots: roots, Namespace: strings.TrimSpace(string(ns)), Issuer: issuer, Log: lg,
		Token: func() (string, error) {
			f, err := os.Open(tokenPath)
			if err != nil {
				return "", err
			}
			defer f.Close()
			t, err := io.ReadAll(io.LimitReader(f, maxToken+1))
			if err != nil {
				return "", err
			}
			if len(t) > maxToken {
				return "", errors.New("the account's token file holds more than a token")
			}
			return strings.TrimSpace(string(t)), nil
		},
	})
}

// Namespace is the namespace whose pods are given seats.
func (c *Cluster) Namespace() string { return c.namespace }

// Ready reads the keys the cluster signs its tokens with, so that an
// issuer its cluster does not answer says so at its start.
func (c *Cluster) Ready(ctx context.Context) error {
	if _, err := c.readKeys(ctx); err != nil {
		return fmt.Errorf("issuer: the keys this cluster signs its tokens with do not read (%w). Every account of a cluster reads them at /openid/v1/jwks unless the cluster was told otherwise: the role system:service-account-issuer-discovery gives it", err)
	}
	return nil
}

// get asks the cluster's server for one thing.
func (c *Cluster) get(ctx context.Context, path, accept string, max int64) (int, []byte, error) {
	tok, err := c.token()
	if err != nil {
		return 0, nil, fmt.Errorf("the issuer's own token: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, clusterTime)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.api+path, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", accept)
	resp, err := c.client.Do(req)
	if err != nil {
		// The error of a request names its address, and nothing of the
		// token: a header is in no error.
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return 0, nil, err
	}
	if int64(len(body)) > max {
		return 0, nil, errors.New("the answer is longer than what was asked for can be")
	}
	return resp.StatusCode, body, nil
}

// ---- the keys ----

type jwkSet struct {
	Keys []jwk `json:"keys"`
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func b64(s string) ([]byte, error) { return base64.RawURLEncoding.Strict().DecodeString(s) }

// public is the key a cluster published, when it is one a cluster signs
// tokens with: RSA of 2048 bits or more, or a curve of NIST's.
func (k *jwk) public() (crypto.PublicKey, bool) {
	if k.Use != "" && k.Use != "sig" {
		return nil, false
	}
	switch k.Kty {
	case "RSA":
		n, err1 := b64(k.N)
		e, err2 := b64(k.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			return nil, false
		}
		exp := 0
		for _, b := range e {
			exp = exp<<8 | int(b)
		}
		mod := new(big.Int).SetBytes(n)
		if bits := mod.BitLen(); bits < 2048 || bits > 8192 || exp < 3 || exp%2 == 0 {
			return nil, false
		}
		return &rsa.PublicKey{N: mod, E: exp}, true
	case "EC":
		var curve elliptic.Curve
		switch k.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, false
		}
		x, err1 := b64(k.X)
		y, err2 := b64(k.Y)
		size := (curve.Params().BitSize + 7) / 8
		if err1 != nil || err2 != nil || len(x) > size || len(y) > size {
			return nil, false
		}
		point := make([]byte, 1+2*size)
		point[0] = 4
		copy(point[1+size-len(x):], x)
		copy(point[1+2*size-len(y):], y)
		pub, err := ecdsa.ParseUncompressedPublicKey(curve, point)
		if err != nil {
			return nil, false
		}
		return pub, true
	}
	return nil, false
}

// readKeys asks the cluster for the keys it signs its tokens with, and
// keeps them.
func (c *Cluster) readKeys(ctx context.Context) ([]clusterKey, error) {
	now := c.now()
	c.mu.Lock()
	c.tried = now
	c.mu.Unlock()
	status, body, err := c.get(ctx, "/openid/v1/jwks", "application/jwk-set+json, application/json", maxKeys)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("the cluster answered %d", status)
	}
	var set jwkSet
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, errors.New("the answer is no set of keys")
	}
	var keys []clusterKey
	for i := range set.Keys {
		if pub, ok := set.Keys[i].public(); ok {
			keys = append(keys, clusterKey{kid: set.Keys[i].Kid, pub: pub})
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("the answer holds no key a token is signed with")
	}
	c.mu.Lock()
	c.keys, c.fetched = keys, now
	c.mu.Unlock()
	return keys, nil
}

func pick(keys []clusterKey, kid string) []clusterKey {
	if kid == "" {
		return keys
	}
	var out []clusterKey
	for _, k := range keys {
		if k.kid == kid {
			out = append(out, k)
		}
	}
	return out
}

// keysOf is the keys a token of that key id may be signed with. The
// keys are read again when they are an hour old and when a token names
// one that is not among them, which is what a cluster that changed its
// key looks like, and never more often than every few seconds: a token
// somebody made up does not have the cluster asked each time.
func (c *Cluster) keysOf(ctx context.Context, kid string) ([]clusterKey, error) {
	look := func() (found []clusterKey, stale, wait bool) {
		now := c.now()
		c.mu.Lock()
		defer c.mu.Unlock()
		stale = c.keys == nil || now.Sub(c.fetched) > keysGoodFor
		wait = !c.tried.IsZero() && now.Sub(c.tried) < keysAgain
		return pick(c.keys, kid), stale, wait
	}
	found, stale, wait := look()
	if !stale && len(found) > 0 {
		return found, nil
	}
	if !wait {
		c.asking.Lock()
		// Another question may have read them meanwhile.
		if found, stale, wait = look(); (stale || len(found) == 0) && !wait {
			_, err := c.readKeys(ctx)
			c.asking.Unlock()
			if err != nil {
				c.log.Warn("the keys the cluster signs its tokens with were not read", "err", err)
				return nil, errCluster
			}
			found, stale, _ = look()
		} else {
			c.asking.Unlock()
		}
	}
	if stale {
		return nil, errCluster
	}
	return found, nil
}

// ---- a token ----

type tokenHead struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

// audiences is the "aud" of a token: a list, or one text.
type audiences []string

func (a *audiences) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = audiences{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

type tokenClaims struct {
	Aud audiences `json:"aud"`
	Exp float64   `json:"exp"`
	Nbf float64   `json:"nbf"`
	K8s struct {
		Namespace string `json:"namespace"`
		Pod       struct {
			Name string `json:"name"`
			UID  string `json:"uid"`
		} `json:"pod"`
	} `json:"kubernetes.io"`
}

// signedBy reports that sig is the signature of signed under key, by
// the algorithm the token names. The algorithm is held to the kind of
// the key: a token cannot name one that takes a public key for a
// secret, or none.
func signedBy(alg string, key crypto.PublicKey, signed, sig []byte) bool {
	switch alg {
	case "RS256":
		k, ok := key.(*rsa.PublicKey)
		if !ok {
			return false
		}
		h := sha256.Sum256(signed)
		return rsa.VerifyPKCS1v15(k, crypto.SHA256, h[:], sig) == nil
	case "ES256", "ES384", "ES512":
		k, ok := key.(*ecdsa.PublicKey)
		if !ok {
			return false
		}
		var curve elliptic.Curve
		var h []byte
		switch alg {
		case "ES256":
			s := sha256.Sum256(signed)
			curve, h = elliptic.P256(), s[:]
		case "ES384":
			s := sha512.Sum384(signed)
			curve, h = elliptic.P384(), s[:]
		default:
			s := sha512.Sum512(signed)
			curve, h = elliptic.P521(), s[:]
		}
		size := (curve.Params().BitSize + 7) / 8
		if k.Curve != curve || len(sig) != 2*size {
			return false
		}
		return ecdsa.Verify(k, h, new(big.Int).SetBytes(sig[:size]), new(big.Int).SetBytes(sig[size:]))
	}
	return false
}

// read checks a token and gives what it says: the cluster signed it, it
// is in its time, it was made for this issuer and it names a pod.
func (c *Cluster) read(ctx context.Context, token []byte) (*tokenClaims, error) {
	if len(token) == 0 {
		return nil, errNoToken
	}
	if len(token) > maxToken {
		return nil, errNotAToken
	}
	text := strings.TrimSpace(string(token))
	parts := strings.Split(text, ".")
	if len(parts) != 3 {
		return nil, errNotAToken
	}
	rawHead, err1 := b64(parts[0])
	rawClaims, err2 := b64(parts[1])
	sig, err3 := b64(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return nil, errNotAToken
	}
	var head tokenHead
	if json.Unmarshal(rawHead, &head) != nil {
		return nil, errNotAToken
	}
	switch head.Alg {
	case "RS256", "ES256", "ES384", "ES512":
	default:
		return nil, errNotAToken
	}
	keys, err := c.keysOf(ctx, head.Kid)
	if err != nil {
		return nil, err
	}
	signed := []byte(parts[0] + "." + parts[1])
	ok := false
	for _, k := range keys {
		if signedBy(head.Alg, k.pub, signed, sig) {
			ok = true
			break
		}
	}
	if !ok {
		return nil, errUnknownToken
	}
	var cl tokenClaims
	if json.Unmarshal(rawClaims, &cl) != nil {
		return nil, errNotAToken
	}
	now := float64(c.now().Unix())
	if cl.Exp <= 0 || now >= cl.Exp || now+notYetSlack.Seconds() < cl.Nbf {
		return nil, errUnknownToken
	}
	// For this issuer and for nothing else: a token that is good for
	// another audience too is one somebody else may be shown.
	if len(cl.Aud) != 1 || cl.Aud[0] != c.audience {
		return nil, errAudience
	}
	if !podName.MatchString(cl.K8s.Pod.Name) || !podUID.MatchString(cl.K8s.Pod.UID) || cl.K8s.Namespace == "" {
		return nil, errNoPod
	}
	if cl.K8s.Namespace != c.namespace {
		return nil, errNamespace
	}
	return &cl, nil
}

// ---- the pod ----

type podObject struct {
	Metadata struct {
		Name              string            `json:"name"`
		Namespace         string            `json:"namespace"`
		UID               string            `json:"uid"`
		Labels            map[string]string `json:"labels"`
		DeletionTimestamp *string           `json:"deletionTimestamp"`
	} `json:"metadata"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

// May is who may ask in a cluster: a pod of the issuer's namespace that
// carries the label, shown by the token the cluster made for it and for
// this issuer. The name it gives is the pod's, with its uid: a later
// pod of the same name is another.
func (c *Cluster) May(ctx context.Context, _ Asker, token []byte) (string, error) {
	cl, err := c.read(ctx, token)
	if err != nil {
		return "", err
	}
	name, uid := cl.K8s.Pod.Name, cl.K8s.Pod.UID
	status, body, err := c.get(ctx, "/api/v1/namespaces/"+url.PathEscape(c.namespace)+"/pods/"+url.PathEscape(name), "application/json", maxPod)
	if err != nil {
		c.log.Warn("a pod was not read", "pod", name, "err", err)
		return "", errCluster
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return "", errGone
	default:
		c.log.Warn("a pod was not read: the issuer's account reads the pods of its namespace", "pod", name, "status", status)
		return "", errCluster
	}
	var pod podObject
	if json.Unmarshal(body, &pod) != nil {
		c.log.Warn("a pod was not read: the answer is no pod", "pod", name)
		return "", errCluster
	}
	m := &pod.Metadata
	if m.Name != name || m.Namespace != c.namespace {
		c.log.Warn("a pod was not read: the answer is another pod's", "pod", name)
		return "", errCluster
	}
	if m.UID != uid {
		return "", errReplaced
	}
	if _, ok := m.Labels[SeatLabel]; !ok {
		return "", errNoLabel
	}
	if m.DeletionTimestamp != nil {
		return "", errDeleting
	}
	if pod.Status.Phase == "Succeeded" || pod.Status.Phase == "Failed" {
		return "", errEnded
	}
	return name + "/" + uid, nil
}
