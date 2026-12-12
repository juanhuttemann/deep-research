package tools

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/net/http/httpproxy"
)

// Env is what a run takes from the environment, as it was when its
// configuration was loaded: the variables, and the certificates they name,
// read then. The run's clients are made at different times, the page readers
// at their first page, and one that read the file itself could find another
// certificate in it than the run started with.
type Env struct {
	vars  []string
	roots *x509.CertPool
}

// NewEnv is the environment of vars; nil vars are this process's, whatever
// they are when asked for.
func NewEnv(vars []string) *Env { return &Env{vars: vars, roots: rootsFor(vars)} }

// Vars are the variables, as exec.Cmd.Env takes them; nil for this process's.
func (e *Env) Vars() []string {
	if e == nil {
		return nil
	}
	return e.vars
}

// LookPathIn is exec.LookPath by env's PATH; a nil env is this process's.
// exec looks a name up by the process's PATH whatever environment the
// command is given, and `drsh serve` changes that one under a run when the
// .env is edited.
func LookPathIn(name string, env []string) (string, error) {
	if env == nil || filepath.Base(name) != name {
		return exec.LookPath(name)
	}
	path, _ := LookupEnv(env, "PATH")
	for _, dir := range filepath.SplitList(path) {
		// As exec.LookPath: a program is never run from a relative entry.
		if !filepath.IsAbs(dir) {
			continue
		}
		if bin, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return bin, nil
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// LookupEnv is os.LookupEnv in env; a nil env is this process's.
func LookupEnv(env []string, name string) (value string, ok bool) {
	if env == nil {
		return os.LookupEnv(name)
	}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		// Windows ignores case in names: its PATH is spelled Path.
		if k == name || runtime.GOOS == "windows" && strings.EqualFold(k, name) {
			value, ok = v, true
		}
	}
	return value, ok
}

// Transport is the default HTTP transport with the proxies and the trusted
// certificates e names; a nil e is this process's. Go reads those
// variables once per process, so with the default one an edit to the .env
// that `drsh serve` follows never changed them.
func Transport(e *Env) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if e == nil {
		e = NewEnv(nil)
	}
	env := e.vars
	// The default's may be the shell's (loadPlatformRoots).
	if e.roots != nil || tr.TLSClientConfig != nil {
		if tr.TLSClientConfig == nil {
			tr.TLSClientConfig = &tls.Config{}
		}
		tr.TLSClientConfig.RootCAs = e.roots
	}
	if env == nil {
		return tr
	}
	either := func(name string) string {
		if v, _ := LookupEnv(env, name); v != "" {
			return v
		}
		v, _ := LookupEnv(env, strings.ToLower(name))
		return v
	}
	method, _ := LookupEnv(env, "REQUEST_METHOD")
	proxy := (&httpproxy.Config{HTTPProxy: either("HTTP_PROXY"), HTTPSProxy: either("HTTPS_PROXY"),
		NoProxy: either("NO_PROXY"), CGI: method != ""}).ProxyFunc()
	tr.Proxy = func(r *http.Request) (*url.URL, error) { return proxy(r.URL) }
	return tr
}
