package tools

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	certFileEnv = "SSL_CERT_FILE"
	certDirEnv  = "SSL_CERT_DIR"
)

// goFile and goDir are the overrides Go's own roots are loaded by, which it
// does once per process: the shell's, before a .env adds any (config has them
// loaded by then, see its dotEnvVars), and none on the systems with a
// verifier of their own.
var goFile, goDir = loadPlatformRoots(runtime.GOOS)

// loadPlatformRoots has Go load the system's verifier where there is one,
// whatever the shell overrides: the first load is the only one, and after a
// shell's file a .env could not ask for the system's back. The process's
// default transport is given the shell's certificates instead.
func loadPlatformRoots(goos string) (file, dir string) {
	file, dir = os.Getenv(certFileEnv), os.Getenv(certDirEnv)
	if !hasPlatformRoots(goos) || file == "" && dir == "" {
		return file, dir
	}
	for name, v := range map[string]string{certFileEnv: file, certDirEnv: dir} {
		if v != "" {
			_ = os.Unsetenv(name)
			defer func() { _ = os.Setenv(name, v) }()
		}
	}
	_, _ = x509.SystemCertPool()
	if tr, ok := http.DefaultTransport.(*http.Transport); ok && !keepsPlatformRoots(goos, nil) {
		tr.TLSClientConfig = &tls.Config{RootCAs: readRoots(file, dir)}
	}
	return "", ""
}

func hasPlatformRoots(goos string) bool { return goos == "windows" || goos == "darwin" }

// rootsFor is the certificates env trusts; nil for the ones Go loaded.
func rootsFor(env []string) *x509.CertPool {
	file, _ := LookupEnv(env, certFileEnv)
	dir, _ := LookupEnv(env, certDirEnv)
	if file == goFile && dir == goDir || keepsPlatformRoots(runtime.GOOS, env) {
		return nil
	}
	return readRoots(file, dir)
}

// readRoots reads what crypto/x509 would in a process started with these
// overrides.
func readRoots(file, dir string) *x509.CertPool {
	files, dirs := defaultRoots()
	if file != "" {
		files = []string{file}
	}
	if dir != "" {
		dirs = filepath.SplitList(dir)
	}
	// Unreadable ones leave the pool short of them, and a server they vouch
	// for is refused: trust never falls back to more than was asked for.
	roots := x509.NewCertPool()
	for _, f := range files {
		if pem, err := os.ReadFile(f); err == nil {
			roots.AppendCertsFromPEM(pem)
			break
		}
	}
	for _, d := range dirs {
		entries, _ := os.ReadDir(d)
		for _, e := range entries {
			if pem, err := os.ReadFile(filepath.Join(d, e.Name())); err == nil {
				roots.AppendCertsFromPEM(pem)
			}
		}
	}
	return roots
}

// keepsPlatformRoots reports whether env asks, as Go lets it on the systems
// with a verifier of their own, for that verifier whatever the overrides say.
func keepsPlatformRoots(goos string, env []string) bool {
	if !hasPlatformRoots(goos) {
		return false
	}
	settings, _ := LookupEnv(env, "GODEBUG")
	value := ""
	for s := range strings.SplitSeq(settings, ",") {
		if k, v, _ := strings.Cut(s, "="); k == "x509sslcertoverrideplatform" {
			value = v // the last one counts
		}
	}
	return value == "0"
}

// defaultRoots are crypto/x509's own places to look, which it does not
// export: the first file found, and every directory. macOS and Windows have
// none; there an override takes the place of the system's verifier.
func defaultRoots() (files, dirs []string) {
	switch {
	case runtime.GOOS == "linux":
		return []string{
			"/etc/ssl/certs/ca-certificates.crt",
			"/etc/pki/tls/certs/ca-bundle.crt",
			"/etc/ssl/ca-bundle.pem",
			"/etc/pki/tls/cacert.pem",
			"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
			"/etc/ssl/cert.pem",
		}, []string{
			"/etc/ssl/certs",
			"/etc/pki/tls/certs",
		}
	case strings.HasSuffix(runtime.GOOS, "bsd") || runtime.GOOS == "dragonfly":
		return []string{
			"/usr/local/etc/ssl/cert.pem",
			"/etc/ssl/cert.pem",
			"/usr/local/share/certs/ca-root-nss.crt",
			"/etc/openssl/certs/ca-certificates.crt",
		}, []string{
			"/etc/ssl/certs",
			"/usr/local/share/certs",
			"/etc/openssl/certs",
		}
	}
	return nil, nil
}
