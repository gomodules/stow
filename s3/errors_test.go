package s3

import (
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

func TestErrorClassification(t *testing.T) {
	notFound := fmt.Errorf("wrapped: %w", &types.NotFound{})
	if !isNotFound(notFound) {
		t.Error("types.NotFound (HEAD 404) must classify as not found")
	}
	generic := fmt.Errorf("wrapped: %w", &smithy.GenericAPIError{Code: "NotFound"})
	if !isNotFound(generic) {
		t.Error("generic NotFound api error must classify as not found")
	}
	if !isAPIErrorCode(fmt.Errorf("x: %w", &types.NoSuchBucket{}), "NoSuchBucket") {
		t.Error("NoSuchBucket not recognized")
	}
	if isNotFound(fmt.Errorf("plain")) || isNotFound(nil) {
		t.Error("non api errors are not 'not found'")
	}
}

func TestEndpointWithScheme(t *testing.T) {
	for in, want := range map[string]string{
		"localhost:9000":         "https://localhost:9000",
		"http://localhost:9000":  "http://localhost:9000",
		"https://localhost:9000": "https://localhost:9000",
	} {
		if got := endpointWithScheme(in, false); got != want {
			t.Errorf("%s: got %s want %s", in, got, want)
		}
	}
	if got := endpointWithScheme("localhost:9000", true); got != "http://localhost:9000" {
		t.Errorf("disable_ssl: got %s", got)
	}
}
