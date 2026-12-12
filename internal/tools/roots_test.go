package tools

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// privateServer is an HTTPS server certified by a CA of its own, and the
// file that CA's certificate is in.
func privateServer(t *testing.T, name string) (url, caFile string) {
	t.Helper()
	sign := func(tmpl, parent *x509.Certificate, signer *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if signer == nil {
			parent, signer = tmpl, key
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, signer)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return cert, key
	}
	from, to := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	ca, caKey := sign(&x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: from, NotAfter: to, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, nil, nil)
	leaf, leafKey := sign(&x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "server"},
		NotBefore: from, NotAfter: to, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}, ca, caKey)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leaf.Raw}, PrivateKey: leafKey}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	caFile = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv.URL, caFile
}

// Go loads its trusted certificates once per process, so a private
// endpoint's CA changed in the .env that serve follows waited for a restart.
func TestTransportTrustsItsEnvironmentsCertificates(t *testing.T) {
	urlA, caA := privateServer(t, "A")
	urlB, caB := privateServer(t, "B")
	reaches := func(c *http.Client, url string, want bool) {
		t.Helper()
		c.CloseIdleConnections()
		resp, err := c.Get(url)
		if err == nil {
			_ = resp.Body.Close()
		}
		if (err == nil) != want {
			t.Errorf("GET %s: %v, want reached: %v", url, err, want)
		}
	}
	client := func(env string) *http.Client { return &http.Client{Transport: Transport(NewEnv([]string{env}))} }
	first := client("SSL_CERT_FILE=" + caA)
	reaches(first, urlA, true)
	reaches(first, urlB, false)
	second := client("SSL_CERT_DIR=" + filepath.Dir(caB))
	reaches(second, urlB, true)
	reaches(second, urlA, false)
}

// The readers made at their first page opened the certificate file then, so
// a bundle rotated in place gave one run two sets of certificates.
func TestLateReadersTrustWhatTheirRunStartedWith(t *testing.T) {
	_, caA := privateServer(t, "A")
	_, caB := privateServer(t, "B")
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	poolOf := func(path string) *x509.CertPool {
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(read(path))
		return pool
	}
	a, b := poolOf(caA), poolOf(caB)
	bundle := filepath.Join(t.TempDir(), "bundle.pem")
	write := func(from string) {
		t.Helper()
		if err := os.WriteFile(bundle, read(from), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// No scraper: the pages a model names are the built-in reader's too.
	run := func() *SearchTools {
		t.Helper()
		s, err := NewReader(Options{Scraper: ScraperNone, Env: NewEnv([]string{"SSL_CERT_FILE=" + bundle, "SSL_CERT_DIR=" + t.TempDir()})})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	trusts := func(s *SearchTools, want *x509.CertPool) {
		t.Helper()
		for name, r := range map[string]Scraper{"revisit": s.directReader(), "named": s.namedReader()} {
			tls := r.(*DirectClient).HTTPClient.Transport.(*http.Transport).TLSClientConfig
			if tls == nil || !tls.RootCAs.Equal(want) {
				t.Errorf("the %s reader does not trust what its run started with", name)
			}
		}
	}
	write(caA)
	first := run()
	write(caB)
	trusts(first, a)
	trusts(run(), b)
}

// Go's own way to keep the system's verifier holds for a .env's override.
func TestPlatformRootsCanBeKept(t *testing.T) {
	const off = "x509sslcertoverrideplatform=0"
	for _, c := range []struct {
		goos, godebug string
		want          bool
	}{
		{"darwin", off, true},
		{"windows", "http2client=0," + off, true},
		{"darwin", "", false},
		{"windows", off + ",x509sslcertoverrideplatform=1", false},
		{"linux", off, false},
	} {
		if got := keepsPlatformRoots(c.goos, []string{"GODEBUG=" + c.godebug}); got != c.want {
			t.Errorf("%s with GODEBUG=%q: %v, want %v", c.goos, c.godebug, got, c.want)
		}
	}
}

// With the shell's SSL_CERT_FILE loaded as the process's roots, a .env that
// asked for the system's verifier got the shell's file. Only macOS and
// Windows have one, and Go loads once per process, so a child checks it.
func TestPlatformRootsAfterTheShellsFile(t *testing.T) {
	if !hasPlatformRoots(runtime.GOOS) {
		t.Skip("no system verifier here")
	}
	if url := os.Getenv("DRSH_TEST_PRIVATE_URL"); url != "" {
		checkPlatformRoots(t, url)
		return
	}
	url, ca := privateServer(t, "shell")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestPlatformRootsAfterTheShellsFile$")
	cmd.Env = append(os.Environ(), "DRSH_TEST_PRIVATE_URL="+url, certFileEnv+"="+ca, certDirEnv+"=", "GODEBUG=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// checkPlatformRoots is the child's part, its shell's file certifying url.
// DRSH_TEST_PUBLIC_URL adds a site the system verifies, for a run by hand.
func checkPlatformRoots(t *testing.T, url string) {
	reaches := func(rt http.RoundTripper, url string, want bool, what string) {
		t.Helper()
		resp, err := (&http.Client{Transport: rt}).Get(url)
		if err == nil {
			_ = resp.Body.Close()
		}
		if (err == nil) != want {
			t.Errorf("%s: GET %s: %v, want reached: %v", what, url, err, want)
		}
	}
	reaches(http.DefaultTransport, url, true, "the default client")
	reaches(Transport(nil), url, true, "the process's environment")
	reaches(Transport(NewEnv(os.Environ())), url, true, "a load's environment")
	native := Transport(NewEnv(append(os.Environ(), certDirEnv+"="+t.TempDir(), "GODEBUG=x509sslcertoverrideplatform=0")))
	reaches(native, url, false, "the system's verifier")
	// An empty pool equals Go's unless that one stands for the system's.
	if sys, err := x509.SystemCertPool(); err != nil || sys.Equal(x509.NewCertPool()) || sys.Equal(readRoots(os.Getenv(certFileEnv), "")) {
		t.Errorf("Go's roots are not the system's: %v", err)
	}
	if public := os.Getenv("DRSH_TEST_PUBLIC_URL"); public != "" {
		reaches(native, public, true, "the system's verifier")
		reaches(Transport(nil), public, false, "the shell's file")
	}
}
