package main

import (
	"errors"
	"hash/maphash"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	attemptsPerAddress = 12
	attemptsPerAccount = 30
	attemptsPerSession = 10
)

// loginLimiter counts recent attempts in a fixed number of slots chosen by a secret
// hash. Unlike a growing table, junk requests can neither push out someone's count
// nor fill it up and block everyone.
type loginLimiter struct {
	sync.Mutex
	seed      maphash.Seed
	addresses [16384]attempts
	accounts  [16384]attempts
	sessions  [16384]attempts
	known     [4096]uint64
}
type attempts struct {
	count   int
	expires time.Time
}

func (l *loginLimiter) allow(slots *[16384]attempts, key string, limit int) bool {
	l.Lock()
	defer l.Unlock()
	if l.seed == (maphash.Seed{}) {
		l.seed = maphash.MakeSeed()
	}
	slot := &slots[maphash.String(l.seed, key)%uint64(len(slots))]
	if now := time.Now(); now.After(slot.expires) {
		*slot = attempts{expires: now.Add(time.Minute)}
	}
	if slot.count >= limit {
		return false
	}
	slot.count++
	return true
}

// knownSlot finds where a sign-in to this account from this address is remembered.
func (l *loginLimiter) knownSlot(username, address string) (*uint64, uint64) {
	if l.seed == (maphash.Seed{}) {
		l.seed = maphash.MakeSeed()
	}
	hash := maphash.String(l.seed, strings.ToLower(username)+" "+address) | 1
	return &l.known[hash>>1%uint64(len(l.known))], hash
}

// remember lets this address keep signing in while others guess at the account.
func (l *loginLimiter) remember(username, address string) {
	l.Lock()
	defer l.Unlock()
	slot, hash := l.knownSlot(username, address)
	*slot = hash
}

func (l *loginLimiter) remembers(username, address string) bool {
	l.Lock()
	defer l.Unlock()
	slot, hash := l.knownSlot(username, address)
	return *slot == hash
}

// allowPasswordAttempt limits guesses from one address and, so that changing address
// does not help, guesses at one account. An address that has signed in to the account
// skips the second limit, so strangers cannot keep its owner out.
func (a *app) allowPasswordAttempt(r *http.Request, username string) bool {
	limiter := &a.auth.attempts
	if passwordsWaiting.Load() >= maxPasswordsWaiting || !limiter.allow(&limiter.addresses, clientAddress(r), attemptsPerAddress) {
		return false
	}
	return username == "" || limiter.remembers(username, clientAddress(r)) || limiter.allow(&limiter.accounts, strings.ToLower(username), attemptsPerAccount)
}

// allowConfirmation limits guesses at the current password from one open session. It is
// counted apart from sign-ins, so nobody else's guesses can stop the owner confirming.
func (a *app) allowConfirmation(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookie)
	limiter := &a.auth.attempts
	return err == nil && passwordsWaiting.Load() < maxPasswordsWaiting && limiter.allow(&limiter.sessions, tokenHash(cookie.Value), attemptsPerSession)
}

// Each password takes 64 MB to hash, so a burst of sign-ins could use up the server's
// memory. A few run at once, a short queue waits and the rest are refused.
const maxPasswordsWaiting = 20

var errPasswordsBusy = errors.New("too many passwords are being checked")

var (
	passwordSlots    = make(chan struct{}, 3)
	passwordsWaiting atomic.Int32
)

func passwordDigest(password string, salt []byte) ([]byte, error) {
	select {
	case passwordSlots <- struct{}{}:
	default:
		// Counted before it is compared, so a burst cannot slip past together.
		if passwordsWaiting.Add(1) > maxPasswordsWaiting {
			passwordsWaiting.Add(-1)
			return nil, errPasswordsBusy
		}
		passwordSlots <- struct{}{}
		passwordsWaiting.Add(-1)
	}
	defer func() { <-passwordSlots }()
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32), nil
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
