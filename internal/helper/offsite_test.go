package helper

import (
	"strings"
	"testing"
)

func TestOffsiteCheck(t *testing.T) {
	good := []OffsiteConfig{
		{Kind: "s3", Bucket: "my-backups", AccessKey: "AKIAEXAMPLE", SecretKey: "abc/DEF+ghi=123", Path: "/project-own/server1/"},
		{Kind: "s3", Endpoint: "https://s3.eu-central-003.backblazeb2.com", Bucket: "b2-bucket", AccessKey: "0031234", SecretKey: "K003abcdefgh", Path: "own"},
		{Kind: "s3", Endpoint: "http://127.0.0.1:9000", Bucket: "test", AccessKey: "minio", SecretKey: "minio-secret", Path: ""},
		{Kind: "s3", Endpoint: "http://192.168.1.20:9000", Bucket: "nas", AccessKey: "nas", SecretKey: "nas-secret-1"},
		{Kind: "sftp", Host: "backup.example.com", User: "backup", Path: "project-own"},
		{Kind: "sftp", Host: "192.168.1.20", Port: 2222, User: "nas_user", Path: "/volume1/backups"},
	}
	for _, c := range good {
		if err := c.Check(); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	bad := []OffsiteConfig{
		{Kind: "ftp", Path: "x"},
		{Kind: "s3", Bucket: "Has_Upper", AccessKey: "k", SecretKey: "secret123"},
		{Kind: "s3", Bucket: "ok-bucket", AccessKey: "key\nsecret_access_key = x", SecretKey: "secret123"},
		{Kind: "s3", Bucket: "ok-bucket", AccessKey: "key", SecretKey: "bad secret with spaces"},
		{Kind: "s3", Endpoint: "http://s3.example.com", Bucket: "ok-bucket", AccessKey: "key", SecretKey: "secret123"}, // keys in the clear
		{Kind: "s3", Endpoint: "https://user:pw@s3.example.com", Bucket: "ok-bucket", AccessKey: "key", SecretKey: "secret123"},
		{Kind: "s3", Bucket: "ok-bucket", AccessKey: "key", SecretKey: "secret123", Path: "a/../../etc"},
		{Kind: "s3", Bucket: "ok-bucket", AccessKey: "key", SecretKey: "secret123", Path: "--config=/tmp/x"},
		{Kind: "sftp", Host: "-oProxyCommand=x", User: "backup"},
		{Kind: "sftp", Host: "backup.example.com", User: "Root User"},
		{Kind: "sftp", Host: "backup.example.com", User: "backup", Port: 70000},
	}
	for _, c := range bad {
		if err := c.Check(); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}

func TestRcloneConf(t *testing.T) {
	c := OffsiteConfig{Kind: "s3", Endpoint: "https://r2.example.com", Bucket: "bk", AccessKey: "AK", Path: "own/server1"}
	conf := c.rcloneConf("SECRET", false)
	for _, want := range []string{"[own-offsite]", "type = s3", "provider = Other", "access_key_id = AK", "secret_access_key = SECRET", "endpoint = https://r2.example.com"} {
		if !strings.Contains(conf, want) {
			t.Errorf("missing %q in\n%s", want, conf)
		}
	}
	if c.target() != "own-offsite:bk/own/server1" {
		t.Errorf("target %q", c.target())
	}
	aws := OffsiteConfig{Kind: "s3", Bucket: "bk", AccessKey: "AK"}.rcloneConf("S", false)
	if !strings.Contains(aws, "provider = AWS") || !strings.Contains(aws, "region = us-east-1") {
		t.Errorf("AWS settings:\n%s", aws)
	}
	s := OffsiteConfig{Kind: "sftp", Host: "nas.local", User: "bk", Port: 22, Path: "backups"}
	conf = s.rcloneConf("", true)
	if !strings.Contains(conf, "key_file = /etc/own/offsite-key") || !strings.Contains(conf, "known_hosts_file") || s.target() != "own-offsite:backups" {
		t.Errorf("sftp settings:\n%s\ntarget %s", conf, s.target())
	}
}

func TestRcloneError(t *testing.T) {
	out := `2026/11/29 22:30:01 ERROR : Attempt 1/3 failed with 1 errors and: AccessDenied: Access Denied
2026/11/29 22:30:02 Failed to mkdir: AccessDenied: Access Denied`
	if got := rcloneError(out); !strings.Contains(got, "Access Denied") {
		t.Errorf("got %q", got)
	}
}

func TestCloudOffsite(t *testing.T) {
	printed := "Paste the following into your remote machine --->\n{\"access_token\":\"ya29.a0AfB\",\"token_type\":\"Bearer\",\"refresh_token\":\"1//0gX\",\"expiry\":\"2026-12-01T10:00:00Z\"}\n<---End paste"
	c := OffsiteConfig{Kind: "drive", Token: printed}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.Token, `{"access_token":"ya29.a0AfB"`) || strings.Contains(c.Token, "\n") || c.Path != "Project-OWN-backups" {
		t.Errorf("config = %+v", c)
	}
	conf := c.rcloneConf(c.Token, false)
	if !strings.Contains(conf, "type = drive\nscope = drive.file\ntoken = {") {
		t.Errorf("rclone settings:\n%s", conf)
	}
	if c.target() != offsiteRemote+":Project-OWN-backups" {
		t.Errorf("target = %s", c.target())
	}
	od := OffsiteConfig{Kind: "onedrive", Path: "backups", driveID: "b!abc", driveType: "personal"}
	if !strings.Contains(od.rcloneConf(`{"access_token":"x"}`, false), "type = onedrive\ntoken = {\"access_token\":\"x\"}\ndrive_id = b!abc\ndrive_type = personal\n") {
		t.Error("OneDrive settings")
	}
	for _, bad := range []string{"not a token", `{"access_token":""}`, `{"access_token":"a","refresh_token":""}`, "{broken"} {
		c := OffsiteConfig{Kind: "drive", Token: bad}
		if c.Check() == nil {
			t.Errorf("token %q was accepted", bad)
		}
	}
}
