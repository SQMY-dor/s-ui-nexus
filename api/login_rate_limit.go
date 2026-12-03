package api

import (
	"net"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	loginFailureWindow        = 5 * time.Minute
	loginLockDuration         = 5 * time.Minute
	loginCleanupPeriod        = time.Minute
	maxLoginFailures          = 8
	maxLoginFailuresPerIP     = 24
	maxDistinctUsernamesPerIP = 16
	maxLoginEntries           = 4096
	authActionWindow          = time.Minute
	maxAuthActionsPerWindow   = 30
	maxAuthActionEntries      = 4096
)

type loginAttemptState struct {
	Failures    int
	WindowStart time.Time
	LockedUntil time.Time
}

type ipLoginAttemptState struct {
	Failures     int
	DistinctKeys int
	WindowStart  time.Time
	LockedUntil  time.Time
}

type authActionState struct {
	Count       int
	WindowStart time.Time
}

var loginAttempts = struct {
	sync.Mutex
	entries     map[string]loginAttemptState
	ipEntries   map[string]ipLoginAttemptState
	lastCleanup time.Time
}{
	entries:   make(map[string]loginAttemptState),
	ipEntries: make(map[string]ipLoginAttemptState),
}

var authActionAttempts = struct {
	sync.Mutex
	entries     map[string]authActionState
	lastCleanup time.Time
}{
	entries: make(map[string]authActionState),
}

func loginAttemptKey(c *gin.Context, username string) string {
	return strings.ToLower(strings.TrimSpace(username)) + "\x00" + getRemoteIp(c)
}

func extractKeyIP(key string) string {
	if idx := strings.LastIndexByte(key, '\x00'); idx >= 0 && idx+1 < len(key) {
		return key[idx+1:]
	}
	return ""
}

func directPeerIP(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(c.Request.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(c.Request.RemoteAddr)
}

func loginAllowed(key string) (bool, time.Duration) {
	now := time.Now()
	loginAttempts.Lock()
	defer loginAttempts.Unlock()
	cleanupLoginAttemptsLocked(now)
	if ip := extractKeyIP(key); ip != "" {
		if ipState, ok := loginAttempts.ipEntries[ip]; ok {
			if now.Before(ipState.LockedUntil) {
				return false, time.Until(ipState.LockedUntil).Round(time.Second)
			}
			if now.Sub(ipState.WindowStart) >= loginFailureWindow {
				delete(loginAttempts.ipEntries, ip)
			}
		}
	}
	state, exists := loginAttempts.entries[key]
	if !exists {
		if len(loginAttempts.entries) >= maxLoginEntries {
			return false, loginFailureWindow
		}
		return true, 0
	}
	if now.Before(state.LockedUntil) {
		return false, time.Until(state.LockedUntil).Round(time.Second)
	}
	if now.Sub(state.WindowStart) >= loginFailureWindow {
		delete(loginAttempts.entries, key)
		return true, 0
	}
	return true, 0
}

func recordLoginFailure(key string) {
	now := time.Now()
	loginAttempts.Lock()
	defer loginAttempts.Unlock()
	cleanupLoginAttemptsLocked(now)
	state, exists := loginAttempts.entries[key]
	if ip := extractKeyIP(key); ip != "" {
		if loginAttempts.ipEntries == nil {
			loginAttempts.ipEntries = make(map[string]ipLoginAttemptState)
		}
		ipState := loginAttempts.ipEntries[ip]
		if ipState.WindowStart.IsZero() || now.Sub(ipState.WindowStart) >= loginFailureWindow {
			ipState = ipLoginAttemptState{WindowStart: now}
		}
		ipState.Failures++
		if !exists {
			if ipState.DistinctKeys >= maxDistinctUsernamesPerIP {
				ipState.LockedUntil = now.Add(loginLockDuration)
				loginAttempts.ipEntries[ip] = ipState
				return
			}
			ipState.DistinctKeys++
		}
		if ipState.Failures >= maxLoginFailuresPerIP {
			ipState.LockedUntil = now.Add(loginLockDuration)
		}
		if _, ipExists := loginAttempts.ipEntries[ip]; ipExists || len(loginAttempts.ipEntries) < maxLoginEntries {
			loginAttempts.ipEntries[ip] = ipState
		}
	}
	if !exists && len(loginAttempts.entries) >= maxLoginEntries {
		return
	}
	if state.WindowStart.IsZero() || now.Sub(state.WindowStart) >= loginFailureWindow {
		state = loginAttemptState{WindowStart: now}
	}
	state.Failures++
	if state.Failures >= maxLoginFailures {
		state.LockedUntil = now.Add(loginLockDuration)
	}
	loginAttempts.entries[key] = state
}

func cleanupLoginAttemptsLocked(now time.Time) {
	if loginAttempts.lastCleanup.IsZero() || now.Sub(loginAttempts.lastCleanup) >= loginCleanupPeriod {
		for entryKey, entry := range loginAttempts.entries {
			if now.After(entry.LockedUntil) && now.Sub(entry.WindowStart) >= loginFailureWindow {
				delete(loginAttempts.entries, entryKey)
			}
		}
		for ipKey, entry := range loginAttempts.ipEntries {
			if now.After(entry.LockedUntil) && now.Sub(entry.WindowStart) >= loginFailureWindow {
				delete(loginAttempts.ipEntries, ipKey)
			}
		}
		loginAttempts.lastCleanup = now
	}
}

func clearLoginFailures(key string) {
	loginAttempts.Lock()
	delete(loginAttempts.entries, key)
	if ip := extractKeyIP(key); ip != "" {
		if ipState, ok := loginAttempts.ipEntries[ip]; ok && !time.Now().Before(ipState.LockedUntil) {
			delete(loginAttempts.ipEntries, ip)
		}
	}
	loginAttempts.Unlock()
}

func authActionAllowed(c *gin.Context, action string) (bool, time.Duration) {
	now := time.Now()
	key := action + "\x00" + getRemoteIp(c)
	authActionAttempts.Lock()
	defer authActionAttempts.Unlock()
	if authActionAttempts.lastCleanup.IsZero() || now.Sub(authActionAttempts.lastCleanup) >= loginCleanupPeriod || len(authActionAttempts.entries) >= maxAuthActionEntries {
		for k, v := range authActionAttempts.entries {
			if now.Sub(v.WindowStart) >= authActionWindow {
				delete(authActionAttempts.entries, k)
			}
		}
		authActionAttempts.lastCleanup = now
	}
	state, exists := authActionAttempts.entries[key]
	if !exists && len(authActionAttempts.entries) >= maxAuthActionEntries {
		// Evict oldest entry so a single flood cannot lock out unrelated IPs.
		var oldestKey string
		var oldestTime time.Time
		for k, v := range authActionAttempts.entries {
			if oldestKey == "" || v.WindowStart.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.WindowStart
			}
		}
		if oldestKey != "" {
			delete(authActionAttempts.entries, oldestKey)
		}
	}
	if !exists || now.Sub(state.WindowStart) >= authActionWindow {
		authActionAttempts.entries[key] = authActionState{Count: 1, WindowStart: now}
		return true, 0
	}
	if state.Count >= maxAuthActionsPerWindow {
		retryAfter := authActionWindow - now.Sub(state.WindowStart)
		if retryAfter < time.Second {
			retryAfter = time.Second
		}
		return false, retryAfter.Round(time.Second)
	}
	state.Count++
	authActionAttempts.entries[key] = state
	return true, 0
}
