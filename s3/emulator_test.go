package s3

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"testing"

	"gomodules.xyz/stow"
	"gomodules.xyz/stow/test"
)

// TestEmulator exercises the backend against an s3-compatible server. It needs
// S3ENDPOINT (e.g. http://127.0.0.1:8333) and the S3ACCESSKEYID / S3SECRETKEY
// pair; S3V2SIGNING=true switches to signature v2.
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
	keys := []string{"a/one", "a/two", "a/three", "b/four", "top", "with space/and+plus?.txt", "with space/#%&=ü.txt"}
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

	// Browse with a delimiter, over every page size
	for _, count := range []int{1, 2, 3, 100} {
		for _, tc := range []struct {
			prefix, delimiter string
			items, prefixes   []string
		}{
			{"", "/", []string{"top"}, []string{"a/", "b/", "with space/"}},
			{"a/", "/", []string{"a/one", "a/three", "a/two"}, nil},
			{"a", "/", nil, []string{"a/"}},
			{"a/t", "h", []string{"a/two"}, []string{"a/th"}},
		} {
			var items, prefixes []string
			cursor := stow.CursorStart
			for pages := 0; ; pages++ {
				if pages > 20 {
					t.Fatalf("Browse(%q, %q, %d) does not end", tc.prefix, tc.delimiter, count)
				}
				page, err := c.Browse(tc.prefix, tc.delimiter, cursor, count)
				check(err)
				if len(page.Items)+len(page.Prefixes) > count {
					t.Fatalf("Browse(%q, %q, %d) page %v %v", tc.prefix, tc.delimiter, count, page.Items, page.Prefixes)
				}
				for _, i := range page.Items {
					items = append(items, i.ID())
				}
				for _, p := range page.Prefixes {
					// SeaweedFS keeps the directory HasWriteAccess emptied
					if p != ".trash/" {
						prefixes = append(prefixes, p)
					}
				}
				if cursor = page.Cursor; stow.IsCursorEnd(cursor) {
					break
				}
			}
			if !slices.Equal(items, tc.items) || !slices.Equal(prefixes, tc.prefixes) {
				t.Fatalf("Browse(%q, %q, %d) = %q %q, want %q %q", tc.prefix, tc.delimiter, count, items, prefixes, tc.items, tc.prefixes)
			}
		}
	}
	// Items stays recursive
	all, _, err := c.Items("", stow.CursorStart, 100)
	check(err)
	if len(all) != len(keys) {
		t.Fatalf("recursive listing %v", all)
	}

	// ItemByURL with every URL form of a custom endpoint
	ep, err := url.Parse(endpointWithScheme(endpoint, true))
	check(err)
	for _, k := range keys {
		it, err := c.Item(k)
		check(err)
		parsed, err := url.Parse(it.URL().String())
		check(err)
		for _, u := range []*url.URL{
			it.URL(),
			parsed,
			{Scheme: "s3", Host: name, Path: "/" + k},
			{Scheme: ep.Scheme, Host: ep.Host, Path: "/" + name + "/" + k},
			{Scheme: ep.Scheme, Host: name + "." + ep.Host, Path: "/" + k},
		} {
			// go through the string form, as a stored URL would
			if u.Host != "" {
				u, err = url.Parse(u.String())
				check(err)
			}
			byURL, err := loc.ItemByURL(u)
			check(err)
			if byURL.ID() != k {
				t.Fatalf("ItemByURL(%q) id %q != %q", u, byURL.ID(), k)
			}
		}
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

// TestEmulatorSuite runs the shared suite, which expects an empty location.
func TestEmulatorSuite(t *testing.T) {
	endpoint := os.Getenv("S3ENDPOINT")
	if endpoint == "" || os.Getenv("S3ACCESSKEYID") == "" || os.Getenv("S3SECRETKEY") == "" {
		t.Skip("skipping test because missing one or more of S3ENDPOINT S3ACCESSKEYID S3SECRETKEY")
	}
	test.All(t, "s3", stow.ConfigMap{
		"access_key_id": os.Getenv("S3ACCESSKEYID"),
		"secret_key":    os.Getenv("S3SECRETKEY"),
		"region":        "us-east-1",
		"endpoint":      endpoint,
		"disable_ssl":   "true",
		"v2_signing":    os.Getenv("S3V2SIGNING"),
	})
}
