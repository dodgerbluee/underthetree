package main

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	attemptsPerAddress = 12
	attemptsPerAccount = 30
)

type loginLimiter struct {
	sync.Mutex
	buckets map[string]attemptBucket
}
type attemptBucket struct {
	count   int
	expires time.Time
}

func (l *loginLimiter) allow(key string, limit int) bool {
	l.Lock()
	defer l.Unlock()
	now := time.Now()
	if l.buckets == nil {
		l.buckets = make(map[string]attemptBucket)
	}
	for key, entry := range l.buckets {
		if now.After(entry.expires) {
			delete(l.buckets, key)
		}
	}
	entry, exists := l.buckets[key]
	if !exists {
		if len(l.buckets) >= 4096 {
			return false
		}
		entry.expires = now.Add(time.Minute)
	}
	if entry.count >= limit {
		return false
	}
	entry.count++
	l.buckets[key] = entry
	return true
}

// allowPasswordAttempt limits guesses from one address and, so that changing address
// does not help, guesses at one account.
func (a *app) allowPasswordAttempt(r *http.Request, username string) bool {
	if !a.auth.attempts.allow("address "+clientAddress(r), attemptsPerAddress) {
		return false
	}
	return username == "" || a.auth.attempts.allow("account "+strings.ToLower(username), attemptsPerAccount)
}

func local(ip netip.Addr) bool {
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
}

// clientAddress is who is asking. Behind a reverse proxy every connection comes from
// the proxy, which adds the real address to X-Forwarded-For. The header is believed
// only from a local peer, and read from the right because callers can write the left.
func clientAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	client, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	client = client.Unmap()
	if local(client) {
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		nearest := true
		for i := len(hops) - 1; i >= 0; i-- {
			hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
			if err != nil {
				break
			}
			hop = hop.Unmap()
			if nearest || !local(hop) {
				client = hop
			}
			nearest = false
			if !local(hop) {
				break
			}
		}
	}
	if client.Is6() {
		// One household or server usually holds a whole /64.
		if prefix, err := client.WithZone("").Prefix(64); err == nil {
			return prefix.String()
		}
	}
	return client.String()
}
