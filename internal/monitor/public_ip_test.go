package monitor

import (
	"context"
	"testing"
	"time"
)

func TestPublicIPCache(t *testing.T) {
	t.Setenv("TINYPASS_PUBLIC_IP", "203.0.113.37")
	var cache publicIPCache
	calls := 0
	probe := func(ctx context.Context) string {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("expected bounded public IP probe")
		}
		return detectPublicIP(ctx)
	}
	for range 2 {
		if ip := cache.get(t.Context(), probe); ip != "203.0.113.37" || calls != 1 {
			t.Fatalf("expected a single probe of configured address, ip=%q calls=%d", ip, calls)
		}
	}
	cache.next = time.Time{}
	if ip := cache.get(t.Context(), func(context.Context) string { return "172.18.0.2" }); ip != "203.0.113.37" {
		t.Fatalf("last public IP lost on failed refresh: %q", ip)
	}
	cache.next = time.Time{}
	t.Setenv("TINYPASS_PUBLIC_IP", "2001:db8::2")
	if ip := cache.get(t.Context(), probe); ip != "2001:db8::2" {
		t.Fatalf("public IP was not refreshed: %q", ip)
	}
}
