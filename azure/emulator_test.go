package azure

import (
	"bytes"
	"crypto/rand"
	"io"
	"net/url"
	"os"
	"strings"
	"testing"

	"gomodules.xyz/stow"
	"gomodules.xyz/stow/test"
)

// TestStowAzurite runs the shared suite against Azurite. It needs
// AZURITE_BLOB_URL, e.g. http://127.0.0.1:10000/devstoreaccount1, and registers
// a throwaway kind that points the regular location at the emulator.
func TestStowAzurite(t *testing.T) {
	serviceURL := os.Getenv("AZURITE_BLOB_URL")
	if serviceURL == "" {
		t.Skip("skipping test because AZURITE_BLOB_URL is not set")
	}
	// Azurite's well known development account.
	const account = "devstoreaccount1"
	const key = "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw=="

	stow.Register("azurite", func(cfg stow.Config) (stow.Location, error) {
		c, err := newBlobClient(serviceURL, account, key)
		if err != nil {
			return nil, err
		}
		return azuriteLocation{&location{config: cfg, client: c}}, nil
	}, func(u *url.URL) bool { return false }, func(stow.Config) error { return nil })

	l, err := stow.Dial("azurite", stow.ConfigMap{"account": account, "key": key})
	if err != nil {
		t.Fatal(err)
	}
	c, err := l.CreateContainer("stow-zero-page")
	if err != nil {
		t.Fatal(err)
	}
	// A page size of zero means the service default.
	if _, _, err := c.Items(stow.NoPrefix, stow.CursorStart, 0); err != nil {
		t.Error(err)
	}
	if _, _, err := l.Containers(stow.NoPrefix, stow.CursorStart, 0); err != nil {
		t.Error(err)
	}
	if err := l.RemoveContainer(c.ID()); err != nil {
		t.Fatal(err)
	}

	test.All(t, "azurite", stow.ConfigMap{"account": account, "key": key})
}

// azuriteLocation adapts the emulator's path style URLs
// (http://127.0.0.1:10000/devstoreaccount1/<container>/<blob>) to what
// ItemByURL expects of a real account (https://<account>.blob.core.windows.net/...).
type azuriteLocation struct{ *location }

func (l azuriteLocation) ItemByURL(u *url.URL) (stow.Item, error) {
	acc, _ := l.config.Config(ConfigAccount)
	c := *u
	c.Host = acc + ".blob.core.windows.net"
	c.Path = strings.TrimPrefix(c.Path, "/"+acc)
	return l.location.ItemByURL(&c)
}

// Real Azure decodes "+" in a blob URL path as a space, Azurite keeps it
// literal. Put stores "a b" as "a+b" (see container.Put), so on Azurite the
// lookup of "a b" has to be spelled the way it was stored.
type azuriteContainer struct{ stow.Container }

func (c azuriteContainer) Item(id string) (stow.Item, error) {
	return c.Container.Item(strings.ReplaceAll(id, " ", "+"))
}

func (l azuriteLocation) Container(id string) (stow.Container, error) {
	c, err := l.location.Container(id)
	if err != nil {
		return nil, err
	}
	return azuriteContainer{c}, nil
}

func (l azuriteLocation) CreateContainer(id string) (stow.Container, error) {
	c, err := l.location.CreateContainer(id)
	if err != nil {
		return nil, err
	}
	return azuriteContainer{c}, nil
}

func (l azuriteLocation) Containers(prefix, cursor string, count int) ([]stow.Container, string, error) {
	cs, next, err := l.location.Containers(prefix, cursor, count)
	for i := range cs {
		cs[i] = azuriteContainer{cs[i]}
	}
	return cs, next, err
}

func azuriteClient(t *testing.T) *location {
	serviceURL := os.Getenv("AZURITE_BLOB_URL")
	if serviceURL == "" {
		t.Skip("skipping test because AZURITE_BLOB_URL is not set")
	}
	c, err := newBlobClient(serviceURL, "devstoreaccount1", "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw==")
	if err != nil {
		t.Fatal(err)
	}
	return &location{config: stow.ConfigMap{"account": "devstoreaccount1"}, client: c}
}

// TestAzuriteMultipartAndBrowse covers the block upload path (Put switches to it
// for unknown or huge sizes) and delimiter listings.
func TestAzuriteMultipartAndBrowse(t *testing.T) {
	l := azuriteClient(t)
	c, err := l.CreateContainer("stowmultipart")
	if err != nil {
		t.Fatal(err)
	}
	defer l.RemoveContainer("stowmultipart")

	big := make([]byte, 9<<20+17)
	_, _ = rand.Read(big)
	// size 0 means unknown: forces the staged block upload.
	if _, err := c.Put("dir/big", iotestOneByteEOF(big), 0, map[string]interface{}{"k": "v"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Put("dir/small", bytes.NewReader([]byte("x")), 1, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Put("top", bytes.NewReader([]byte("y")), 1, nil); err != nil {
		t.Fatal(err)
	}

	it, err := c.Item("dir/big")
	if err != nil {
		t.Fatal(err)
	}
	if sz, _ := it.Size(); sz != int64(len(big)) {
		t.Fatalf("size %d, want %d", sz, len(big))
	}
	r, err := it.Open()
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if !bytes.Equal(got, big) {
		t.Fatal("block upload round trip differs")
	}
	if md, _ := it.Metadata(); md["k"] != "v" {
		t.Fatalf("metadata %v", md)
	}

	page, err := c.(stow.Container).(interface {
		Browse(string, string, string, int) (*stow.ItemPage, error)
	}).Browse("", "/", stow.CursorStart, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Prefixes) != 1 || page.Prefixes[0] != "dir/" || len(page.Items) != 1 || page.Items[0].ID() != "top" {
		t.Fatalf("browse: prefixes %v items %d", page.Prefixes, len(page.Items))
	}

	// paging with a cursor
	items, next, err := c.Items("dir/", stow.CursorStart, 1)
	if err != nil || len(items) != 1 || next == "" {
		t.Fatalf("page 1: %v %q %v", items, next, err)
	}
	items, next, err = c.Items("dir/", next, 1)
	if err != nil || len(items) != 1 || next != "" {
		t.Fatalf("page 2: %v %q %v", items, next, err)
	}
}

// iotestOneByteEOF returns a reader that hands out the final byte together
// with io.EOF, which io.Reader allows and the old block loop dropped.
func iotestOneByteEOF(b []byte) io.Reader {
	return &eofWithData{r: bytes.NewReader(b)}
}

type eofWithData struct{ r *bytes.Reader }

func (e *eofWithData) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err == nil && e.r.Len() == 0 {
		err = io.EOF
	}
	return n, err
}
