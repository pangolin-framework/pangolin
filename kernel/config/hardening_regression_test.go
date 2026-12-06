package config

import (
	"strings"
	"sync"
	"testing"
)

func TestURLValidatorRequiresNonEmptyHostname(t *testing.T) {
	validate := URL("postgres", "https")

	for _, valid := range []string{
		"postgres://localhost:5432/app",
		"postgres://user:pass@db.internal:5432/app?sslmode=require",
		"postgres://[::1]:5432/app",
		"https://api.example.com",
		"https://127.0.0.1:8443/v1",
	} {
		if err := validate(valid); err != nil {
			t.Fatalf("URL(%q) unexpected error: %v", valid, err)
		}
	}

	for _, invalid := range []string{
		"",
		"postgres://:5432/app",
		"postgres://user:supersecret@:5432/app",
		"https://:443/path",
		"postgres://[]:5432/app",
		"postgres:///app",
		"http://localhost:5432/app",
		"://broken",
	} {
		err := validate(invalid)
		if err == nil {
			t.Fatalf("URL(%q) expected error", invalid)
		}
		if strings.Contains(err.Error(), "supersecret") {
			t.Fatalf("URL error leaked credential: %v", err)
		}
	}
}

func TestLoaderConcurrentLoad(t *testing.T) {
	l := NewLoader([]Rule{{Key: "db.url", Required: true, Validate: URL("postgres")}})
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if id%2 == 0 {
					r, err := l.Load([]Source{{Name: "environment", Values: map[string]string{"db.url": "postgres://db.local:5432/app"}}})
					if err != nil {
						t.Errorf("valid concurrent Load: %v", err)
						continue
					}
					if v, ok := r.Lookup("db.url"); !ok || v != "postgres://db.local:5432/app" {
						t.Errorf("unexpected lookup: %q %v", v, ok)
					}
				} else {
					if _, err := l.Load([]Source{{Name: "environment", Values: map[string]string{"db.url": "postgres://:5432/app"}}}); err == nil {
						t.Errorf("expected error for empty-hostname URL")
					}
				}
			}
		}(i)
	}
	wg.Wait()
}
