package samples_test

import (
	"encoding/json"
	"os"
	"testing"
)

func TestConfigurationUsesExportedPAMScope(t *testing.T) {
	data, err := os.ReadFile("cloud_idaas.json")
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Scope string `json:"scope"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	if config.Scope != "urn:cloud:idaas:pam|.all" {
		t.Fatal("configuration scope differs from the EIAM PAM export")
	}
}
