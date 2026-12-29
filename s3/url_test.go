package s3

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"gomodules.xyz/stow"
)

var oddKeys = []string{
	"key",
	"a/b/c.txt",
	"with space/and+plus?.txt",
	"hash#percent%20 %zz&=;:@.txt",
	"ünïcode/ключ",
	"/leading//double/",
}

// Both the url.URL returned by item.URL() and its string form must parse.
func TestItemURLRoundTrip(t *testing.T) {
	endpoints := []string{
		"", // AWS
		"http://127.0.0.1:8333",
		"https://minio.example.com",
		"minio:9000",
		"minio",
		"http://[::1]:9000",
	}
	for _, endpoint := range endpoints {
		for _, key := range oddKeys {
			c := &container{name: "my.bucket", region: "us-west-2", customEndpoint: endpoint}
			direct := (&item{container: c, properties: properties{Key: &key}}).URL()
			parsed, err := url.Parse(direct.String())
			if err != nil {
				t.Fatal(err)
			}
			ep := ""
			if endpoint != "" {
				ep = endpointWithScheme(endpoint, false)
			}
			for _, u := range []*url.URL{direct, parsed} {
				bucket, got, err := parseItemURL(u, ep)
				if err != nil || bucket != c.name || got != key {
					t.Errorf("endpoint %q, URL %#v: got %q %q %v, want %q %q", endpoint, u, bucket, got, err, c.name, key)
				}
			}
		}
	}
}

func TestParseItemURL(t *testing.T) {
	tests := []struct {
		url, endpoint, bucket, key string
	}{
		// AWS
		{"s3://bucket/a/b", "", "bucket", "a/b"},
		{"https://s3-us-west-2.amazonaws.com/bucket/a/b", "", "bucket", "a/b"},
		{"https://s3.us-west-2.amazonaws.com/bucket/a%20b", "", "bucket", "a b"},
		{"https://s3.dualstack.us-west-2.amazonaws.com/bucket/a", "", "bucket", "a"},
		{"https://s3.amazonaws.com/bucket/a", "", "bucket", "a"},
		{"https://my.bucket.s3.us-west-2.amazonaws.com/a/b", "", "my.bucket", "a/b"},
		{"https://bucket.s3.amazonaws.com/a", "", "bucket", "a"},
		// custom endpoint
		{"s3://bucket/a/b", "https://minio:9000", "bucket", "a/b"},
		{"s3://minio/a", "http://minio", "minio", "a"},
		{"s3://minio:9000/bucket/a/b", "http://minio:9000", "bucket", "a/b"},
		{"http://minio:9000/bucket/a%3F%23", "http://minio:9000", "bucket", "a?#"},
		{"http://MinIO/bucket/a", "http://minio:80", "bucket", "a"},
		{"https://minio:443/bucket/a", "https://minio", "bucket", "a"},
		{"http://bucket.minio:9000/a/b", "http://minio:9000", "bucket", "a/b"},
		{"https://my.bucket.s3.example.com/a", "https://s3.example.com", "my.bucket", "a"},
		{"https://example.com/s3/bucket/a", "https://example.com/s3/", "bucket", "a"},
		{"https://bucket.example.com/s3/a", "https://example.com/s3", "bucket", "a"},
		// errors: empty bucket and key
		{"s3://bucket", "", "", ""},
		{"s3://bucket/", "http://minio:9000", "", ""},
		{"https://s3-us-west-2.amazonaws.com/bucket", "", "", ""},
		{"https://example.com/bucket/a", "", "", ""},
		{"http://other:9000/bucket/a", "http://minio:9000", "", ""},
		{"http://minio:9001/bucket/a", "http://minio:9000", "", ""},
		{"http://bucket.other:9000/a", "http://minio:9000", "", ""},
		{"https://example.com/bucket/a", "https://example.com/s3", "", ""},
	}
	for _, tt := range tests {
		u, err := url.Parse(tt.url)
		if err != nil {
			t.Fatal(err)
		}
		bucket, key, err := parseItemURL(u, tt.endpoint)
		if bucket != tt.bucket || key != tt.key || (err != nil) != (tt.bucket == "") {
			t.Errorf("parseItemURL(%q, %q) = %q, %q, %v", tt.url, tt.endpoint, bucket, key, err)
		}
	}
}

func TestBrowseSendsDelimiter(t *testing.T) {
	var query url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		_, _ = w.Write([]byte(`<ListBucketResult>
<IsTruncated>true</IsTruncated>
<NextContinuationToken>next</NextContinuationToken>
<CommonPrefixes><Prefix>p/a/</Prefix></CommonPrefixes>
</ListBucketResult>`))
	}))
	defer server.Close()

	loc, err := stow.Dial(Kind, stow.ConfigMap{
		ConfigAccessKeyID: "id",
		ConfigSecretKey:   "secret",
		ConfigEndpoint:    server.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	c := &container{name: "bucket", client: loc.(*location).client}

	page, err := c.Browse("p/", "/", "token", 1)
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("delimiter") != "/" || query.Get("continuation-token") != "token" || query.Has("start-after") {
		t.Errorf("query %v", query)
	}
	// a page made of prefixes only still has a next page
	if page.Cursor != "next" || len(page.Prefixes) != 1 || page.Prefixes[0] != "p/a/" {
		t.Errorf("page %+v", page)
	}

	if _, _, err := c.Items("p/", "p/key", 1); err != nil {
		t.Fatal(err)
	}
	if query.Has("delimiter") || query.Has("continuation-token") || query.Get("start-after") != "p/key" {
		t.Errorf("query %v", query)
	}
}
