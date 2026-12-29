package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sgeraldes/claude2kiro/internal/config"
	"github.com/sgeraldes/claude2kiro/internal/profile"
)

// The launched profile is read once, during package initialisation (the
// credit recorder resolves its file then), so a CLAUDE2KIRO_PROFILE inherited
// from the shell would make the whole suite run as that profile: the attach
// tests, the end-to-end tests and the failover fixtures all describe the
// unnamed profile. Say so once instead of failing twenty tests in confusing
// ways.
func TestMain(m *testing.M) {
	if v := os.Getenv(profile.EnvVar); v != "" {
		fmt.Fprintf(os.Stderr, "%s=%q is set in the environment: this test suite runs as the unnamed profile. Unset it and run again.\n", profile.EnvVar, v)
		os.Exit(2)
	}
	os.Exit(runIsolated(m))
}

// runIsolated runs the suite without the developer's home or the network.
// Building the server starts the credit recorder and warms the model catalog in
// the background: a test that forgets to replace them would otherwise call Kiro
// with the developer's own token.
func runIsolated(m *testing.M) int {
	// Some tests run this binary again as another process on their own home,
	// which that process must keep.
	const isolated = "CLAUDE2KIRO_TEST_ISOLATED"
	if os.Getenv(isolated) == "" {
		home, err := os.MkdirTemp("", "claude2kiro-test-home")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		defer os.RemoveAll(home)
		for name, value := range map[string]string{
			"HOME": home, "USERPROFILE": home, isolated: "1",
			"LOCALAPPDATA": filepath.Join(home, "AppData", "Local"),
			"APPDATA":      filepath.Join(home, "AppData", "Roaming"),
			// A proxy on this machine would take a request out.
			"HTTP_PROXY": "", "HTTPS_PROXY": "", "http_proxy": "", "https_proxy": "",
		} {
			if err := os.Setenv(name, value); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
		}
	}
	// Without this, the first test to read the config loads the developer's
	// own, whose fallback profiles change how often a request is resent.
	config.Set(config.Default())

	http.DefaultTransport.(*http.Transport).DialContext = dialLoopback
	dialContext = dialLoopback
	return m.Run()
}

// dialLoopback refuses every address that is not on this machine.
func dialLoopback(ctx context.Context, network, address string) (net.Conn, error) {
	if !isLoopbackHost(address) {
		return nil, fmt.Errorf("a test tried to reach %s: tests only talk to local servers", address)
	}
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

func TestTheSuiteCannotReachTheNetwork(t *testing.T) {
	for name, client := range map[string]*http.Client{
		"default":       http.DefaultClient,
		"proxy":         proxyHttpClient,
		"own transport": boundedClient(time.Second),
	} {
		resp, err := client.Get("http://kiro.invalid/")
		if err == nil {
			resp.Body.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "tests only talk to local servers") {
			t.Errorf("%s: error = %v, want the dial refused", name, err)
		}
	}
}

func TestTheSuiteDoesNotSeeTheDevelopersFolders(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(home, "claude2kiro-test-home") {
		t.Errorf("home = %q, want the suite's own", home)
	}
	for _, name := range []string{"LOCALAPPDATA", "APPDATA"} {
		if dir := os.Getenv(name); !strings.HasPrefix(dir, home) {
			t.Errorf("%s = %q, want it inside %q", name, dir, home)
		}
	}
}
