package main

import (
	"strings"
	"testing"
)

func TestConfiguredBackupUploadOptionParsing(t *testing.T) {
	opts, err := parseBackupUploadOptions([]string{"--manifest", "/var/backups/urmail/urmail-20261202T120000Z.manifest.json", "--configured-destination", "--execute"})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Configured || opts.URI != "" || opts.ManifestPath == "" {
		t.Fatalf("unexpected configured upload options: %+v", opts)
	}
	for _, args := range [][]string{
		{"--manifest", "manifest.json", "--configured-destination", "--uri", "s3://bucket/path"},
		{"--manifest", "manifest.json", "--configured-destination", "--configured-destination"},
		{"--manifest", "manifest.json", "--uri", "s3://bucket/path", "--unexpected"},
	} {
		if _, err := parseBackupUploadOptions(args); err == nil {
			t.Errorf("parseBackupUploadOptions(%q) unexpectedly succeeded", args)
		}
	}
}

func TestConfiguredBackupUploadRequiresCredentialsWithoutExposingValues(t *testing.T) {
	values := map[string]string{
		"URMAIL_BACKUP_S3_ACCESS_KEY_ID": "access-test",
		"URMAIL_BACKUP_S3_SECRET_KEY":    "secret-test",
		"URMAIL_BACKUP_S3_REGION":        "test-region-1",
		"URMAIL_BACKUP_S3_ENDPOINT":      "https://s3.example.invalid",
	}
	creds, err := offsiteEnvFrom(func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	if creds.S3.AccessKeyID != "access-test" || creds.S3.SecretKey != "secret-test" {
		t.Fatalf("configured S3 credentials were not loaded")
	}
	_, err = offsiteEnvFrom(func(string) (string, bool) { return "", false })
	if err == nil {
		t.Fatal("empty configured credentials unexpectedly succeeded")
	}
	if strings.Contains(err.Error(), "secret-test") || strings.Contains(err.Error(), "access-test") {
		t.Fatalf("credential value leaked in error: %v", err)
	}
}
