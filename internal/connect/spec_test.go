package connect

import (
	"context"
	"testing"
)

func TestMissingParamErrors(t *testing.T) {
	cases := []struct {
		cloud, method, want string
	}{
		{"aws", "profile", "connection c: method profile requires profile"},
		{"aws", "static_keys", "connection c: method static_keys requires access_key_id"},
		{"aws", "assume_role", "connection c: method assume_role requires role_arn"},
		{"aws", "role_chain", "connection c: method role_chain requires role_arns"},
		{"aws", "web_identity", "connection c: method web_identity requires role_arn"},
		{"aws", "gcp_federation", "connection c: method gcp_federation requires role_arn"},
		{"azure", "client_secret", "connection c: method client_secret requires tenant_id"},
		{"azure", "client_certificate", "connection c: method client_certificate requires tenant_id"},
		{"azure", "federated_aws", "connection c: method federated_aws requires tenant_id"},
		{"gcp", "service_account_key", "connection c: method service_account_key requires key_json"},
		{"gcp", "impersonation", "connection c: method impersonation requires target_service_account"},
		{"gcp", "workload_identity_federation", "connection c: method workload_identity_federation requires external_account_json"},
	}
	for _, c := range cases {
		f := SpecFile{Cloud: c.cloud, Name: "c", Method: c.method}
		s, err := f.Resolve()
		if err != nil {
			t.Fatal(err)
		}
		_, err = Build(context.Background(), s, nil)
		if err == nil || err.Error() != c.want {
			t.Errorf("%s/%s: got %v want %q", c.cloud, c.method, err, c.want)
		}
	}
}

func TestSecretResolution(t *testing.T) {
	t.Setenv("MY_SECRET", "abc")
	s, err := SpecFile{Cloud: "azure", Name: "n", Method: "client_secret", Secret: map[string]string{"client_secret": "env:MY_SECRET"}}.Resolve()
	if err != nil || s.Secret["client_secret"] != "abc" || s.Mode != "read" {
		t.Fatal(s, err)
	}
	_, err = SpecFile{Cloud: "azure", Name: "n", Method: "client_secret", Secret: map[string]string{"client_secret": "literal"}}.Resolve()
	if err == nil || err.Error() != "secret values must use the env: or file: prefix" {
		t.Fatal(err)
	}
}

func TestWriteConnectionCannotBePinnedToWorker(t *testing.T) {
	_, err := SpecFile{Cloud: "aws", Name: "w", Method: "default_chain", Mode: "write", Worker: "eu"}.Resolve()
	if err == nil {
		t.Fatal("write connection with worker accepted")
	}
	s, err := SpecFile{Cloud: "aws", Name: "r", Method: "default_chain", Worker: "eu"}.Resolve()
	if err != nil || s.Worker != "eu" {
		t.Fatal(s, err)
	}
}
