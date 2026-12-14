package bootstrap

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/cloud-barista/cm-cicada/pkg/api/rest/model"
)

// connectionTo points a connection at the test server.
func connectionTo(t *testing.T, srv *httptest.Server) model.Connection {
	t.Helper()
	host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return model.Connection{ID: "test", Schema: "http", Host: host, Port: int32(p)}
}

// A document the module refuses to serve is reported with its status, not
// parsed as if it were the API document.
func TestFetchAndParseYAMLRejectsErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
	}))
	defer srv.Close()

	spec, err := fetchAndParseYAML(connectionTo(t, srv), "/tumblebug/api/doc.yaml")
	if err == nil {
		t.Fatalf("expected an error for HTTP 404, got spec %+v", spec)
	}
	if !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "Not Found") {
		t.Fatalf("error should name the status and the body, got %q", err)
	}
}

func TestFetchAndParseYAMLReadsDocument(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(sampleSwagger))
	}))
	defer srv.Close()

	spec, err := fetchAndParseYAML(connectionTo(t, srv), "/beetle/api/doc.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if spec.BasePath != "/beetle/api" {
		t.Fatalf("basePath = %q", spec.BasePath)
	}
}
