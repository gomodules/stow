package google

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"

	"gomodules.xyz/stow"
	"gomodules.xyz/stow/test"
)

// TestStowEmulator runs the shared suite against fake-gcs-server. It needs
// STORAGE_EMULATOR_HOST (the client library then talks to the emulator without
// authentication), so the service account is a throwaway one that only has to
// parse.
func TestStowEmulator(t *testing.T) {
	if os.Getenv("STORAGE_EMULATOR_HOST") == "" {
		t.Skip("skipping test because STORAGE_EMULATOR_HOST is not set")
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	sa, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"client_email": "stow@example.iam.gserviceaccount.com",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"token_uri":    "http://127.0.0.1:1/token",
	})
	if err != nil {
		t.Fatal(err)
	}

	cfg := stow.ConfigMap{"json": string(sa), "project_id": "stow-test"}
	testEdgeCases(t, cfg)
	test.All(t, "google", cfg)
}

func testEdgeCases(t *testing.T, cfg stow.Config) {
	l, err := stow.Dial("google", cfg)
	if err != nil {
		t.Fatal(err)
	}
	c, err := l.CreateContainer("stow-edge-cases")
	if err != nil {
		t.Fatal(err)
	}
	defer l.RemoveContainer(c.ID())

	// A source that fails midway must not leave a truncated object behind.
	r := io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(errors.New("source failed")))
	if _, err := c.Put("broken", r, 100, nil); err == nil {
		t.Error("Put: expected the reader's error")
	}
	if _, err := c.Item("broken"); err != stow.ErrNotFound {
		t.Errorf("Item after failed Put: got %v, want ErrNotFound", err)
		c.RemoveItem("broken")
	}

	// A page size of zero means the service default.
	if _, _, err := c.Items(stow.NoPrefix, stow.CursorStart, 0); err != nil {
		t.Error(err)
	}
	if _, _, err := l.Containers(stow.NoPrefix, stow.CursorStart, 0); err != nil {
		t.Error(err)
	}
}
