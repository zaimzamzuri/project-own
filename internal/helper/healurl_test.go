package helper

import "testing"

func TestHealedURL(t *testing.T) {
	for _, x := range []struct {
		cur, domain, want string
		steps             int
	}{
		{"https://shop.example.com", "shop.example.com", "https://shop.example.com", 0},
		{"https://shop.example.com/public", "shop.example.com", "https://shop.example.com", 1},
		{"http://shop.example.com/public", "shop.example.com", "http://shop.example.com", 1},
		{"https://shop.example.com/blog", "shop.example.com", "https://shop.example.com/blog", 0},
		{"https://shop.localhost", "shop.localhost", "http://shop.localhost", 1},
		{"https://shop.localhost/public", "shop.localhost", "http://shop.localhost", 2},
		{"http://shop.localhost", "shop.localhost", "http://shop.localhost", 0},
		{"https://my-real-domain.com", "shop.localhost", "https://my-real-domain.com", 0},
	} {
		now, steps := healedURL(x.cur, x.domain)
		if now != x.want || len(steps) != x.steps {
			t.Errorf("healedURL(%q, %q) = %q with %d steps, want %q with %d", x.cur, x.domain, now, len(steps), x.want, x.steps)
		}
	}
}
