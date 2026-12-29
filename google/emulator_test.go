package google

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"testing"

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

	test.All(t, "google", stow.ConfigMap{"json": string(sa), "project_id": "stow-test"})
}
