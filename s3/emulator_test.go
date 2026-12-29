package s3

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"net/url"
	"os"
	"testing"

	"gomodules.xyz/stow"
)

// TestEmulator exercises the backend against an s3-compatible server. It needs
// S3ENDPOINT (e.g. http://127.0.0.1:8333) and the S3ACCESSKEYID / S3SECRETKEY
// pair; S3V2SIGNING=true switches to signature v2.
//
// It does not run the shared test.All suite: that suite round trips item.URL()
// through ItemByURL, which for a custom endpoint never worked (URL() carries
// the bucket in the path, ItemByURL reads it from the host).
func TestEmulator(t *testing.T) {
	endpoint := os.Getenv("S3ENDPOINT")
	if endpoint == "" || os.Getenv("S3ACCESSKEYID") == "" || os.Getenv("S3SECRETKEY") == "" {
		t.Skip("skipping test because missing one or more of S3ENDPOINT S3ACCESSKEYID S3SECRETKEY")
	}
	cfg := stow.ConfigMap{
		"access_key_id": os.Getenv("S3ACCESSKEYID"),
		"secret_key":    os.Getenv("S3SECRETKEY"),
		"region":        "us-east-1",
		"endpoint":      endpoint,
		"disable_ssl":   "true",
		"v2_signing":    os.Getenv("S3V2SIGNING"),
	}
	loc, err := stow.Dial("s3", cfg)
	if err != nil {
		t.Fatal(err)
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	name := fmt.Sprintf("stowtest%x", rnd)
	c, err := loc.CreateContainer(name)
	check(err)
	defer func() { check(loc.RemoveContainer(name)) }()

	// containers listing, prefix and cursor handling
	cs, _, err := loc.Containers(name, stow.CursorStart, 10)
	check(err)
	if len(cs) != 1 || cs[0].ID() != name {
		t.Fatalf("Containers(%q) = %v", name, cs)
	}
	if _, _, err := loc.Containers("", "no-such-cursor", 10); err != stow.ErrBadCursor {
		t.Fatalf("bad cursor: %v", err)
	}
	if _, err := loc.Container(name + "nope"); err != stow.ErrNotFound {
		t.Fatalf("missing container: %v", err)
	}
	check(c.(stow.Container).(interface{ HasWriteAccess() error }).HasWriteAccess())

	// put, metadata, etag, size, odd key characters
	keys := []string{"a/one", "a/two", "a/three", "b/four", "with space/and+plus?.txt"}
	for _, k := range keys {
		it, err := c.Put(k, bytes.NewReader([]byte("hello "+k)), int64(len("hello "+k)), map[string]interface{}{"Stowmetadata": "foo"})
		check(err)
		if it.ID() != k {
			t.Fatalf("id %q != %q", it.ID(), k)
		}
		etag, err := it.ETag()
		check(err)
		if etag == "" || etag[0] == '"' {
			t.Fatalf("etag %q", etag)
		}
	}
	it, err := c.Item("with space/and+plus?.txt")
	check(err)
	md, err := it.Metadata()
	check(err)
	if md["stowmetadata"] != "foo" {
		t.Fatalf("metadata %v", md)
	}
	if _, err := it.LastMod(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Item("missing"); err != stow.ErrNotFound {
		t.Fatalf("missing item: %v", err)
	}

	// pagination: cursor is the last key of the page
	var got []string
	cursor := stow.CursorStart
	for {
		items, next, err := c.Items("a/", cursor, 2)
		check(err)
		for _, i := range items {
			got = append(got, i.ID())
		}
		if next == "" {
			break
		}
		cursor = next
	}
	if len(got) != 3 {
		t.Fatalf("paged items %v", got)
	}

	// open, ranged read
	it, err = c.Item("a/one")
	check(err)
	r, err := it.Open()
	check(err)
	b, _ := io.ReadAll(r)
	r.Close()
	if string(b) != "hello a/one" {
		t.Fatalf("body %q", b)
	}
	rr, err := it.(stow.ItemRanger).OpenRange(1, 4)
	check(err)
	b, _ = io.ReadAll(rr)
	rr.Close()
	if string(b) != "ello" {
		t.Fatalf("range %q", b)
	}

	// ItemByURL with the documented custom endpoint form s3://<bucket>/<key>
	u, _ := url.Parse("s3://" + name + "/a/one")
	byURL, err := loc.ItemByURL(u)
	check(err)
	if byURL.ID() != "a/one" {
		t.Fatalf("ItemByURL id %q", byURL.ID())
	}

	// multipart upload through the upload manager (> 5 MiB part size)
	big := make([]byte, 12<<20)
	_, _ = rand.Read(big)
	bi, err := c.Put("big", bytes.NewReader(big), int64(len(big)), nil)
	check(err)
	bi, err = c.Item("big")
	check(err)
	if sz, _ := bi.Size(); sz != int64(len(big)) {
		t.Fatalf("size %d", sz)
	}
	rc, err := bi.Open()
	check(err)
	back, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(back, big) {
		t.Fatal("multipart roundtrip differs")
	}

	for _, k := range append(keys, "big") {
		check(c.RemoveItem(k))
	}
}
