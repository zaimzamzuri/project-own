package helper

import (
	"context"
	"encoding/xml"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestS3Region(t *testing.T) {
	for in, want := range map[OffsiteConfig]string{
		{Endpoint: "https://s3.us-east-005.backblazeb2.com"}:   "us-east-005",
		{Endpoint: "https://s3.eu-central-2.wasabisys.com"}:    "eu-central-2",
		{Endpoint: "https://abc.r2.cloudflarestorage.com"}:     "us-east-1",
		{Endpoint: "https://s3.example.com", Region: "fr-par"}: "fr-par",
		{}: "us-east-1",
	} {
		if got := s3Region(in); got != want {
			t.Errorf("%+v: %s", in, got)
		}
	}
}

// TestS3LiveB2 reads a real bucket's settings when given one (B2_ENDPOINT,
// B2_BUCKET, B2_KEY_ID, B2_APP_KEY): the request signing has to be right.
func TestS3LiveB2(t *testing.T) {
	ep, bucket, id, key := os.Getenv("B2_ENDPOINT"), os.Getenv("B2_BUCKET"), os.Getenv("B2_KEY_ID"), os.Getenv("B2_APP_KEY")
	if ep == "" || bucket == "" || id == "" || key == "" {
		t.Skip("no test bucket given")
	}
	if !strings.Contains(ep, "://") {
		ep = "https://" + ep
	}
	c := OffsiteConfig{Kind: "s3", Endpoint: ep, Bucket: bucket, AccessKey: id}
	for _, sub := range []string{"versioning", "object-lock"} {
		body, code, err := s3Get(context.Background(), c, key, sub)
		if err != nil || code != http.StatusOK {
			t.Fatalf("%s: %d %v %s", sub, code, err, s3Problem(body, code, err))
		}
		var any struct {
			XMLName xml.Name
		}
		if xml.Unmarshal(body, &any) != nil {
			t.Errorf("%s: not XML: %.200s", sub, body)
		}
		t.Logf("%s: %.300s", sub, body)
	}
	// a wrong secret is refused: the signature is checked
	if _, code, _ := s3Get(context.Background(), c, key+"x", "versioning"); code == http.StatusOK {
		t.Error("a wrong secret was taken")
	}
}
