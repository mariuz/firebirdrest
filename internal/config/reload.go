package config

import (
	"maps"
	"slices"
)

// reloadable are the settings a running server takes from a new
// configuration on SIGHUP. The others (connections, listeners, pools,
// events, tracing) need a restart.
var reloadable = map[string]func(dst, src *Config){
	"db-anon-role":           func(d, s *Config) { d.DBAnonRole = s.DBAnonRole },
	"db-max-rows":            func(d, s *Config) { d.DBMaxRows = s.DBMaxRows },
	"db-pre-request":         func(d, s *Config) { d.DBPreRequest = s.DBPreRequest },
	"db-safe-updates":        func(d, s *Config) { d.DBSafeUpdates = s.DBSafeUpdates },
	"db-aggregates-enabled":  func(d, s *Config) { d.DBAggregates = s.DBAggregates },
	"db-plan-enabled":        func(d, s *Config) { d.DBPlan = s.DBPlan },
	"db-request-context":     func(d, s *Config) { d.DBRequestContext = s.DBRequestContext },
	"db-tx-end":              func(d, s *Config) { d.DBTxEnd = s.DBTxEnd },
	"db-root-spec":           func(d, s *Config) { d.DBRootSpec = s.DBRootSpec },
	"db-events-roles":        func(d, s *Config) { d.DBEventsRoles = s.DBEventsRoles },
	"jwt-secret":             func(d, s *Config) { d.JWTSecret = s.JWTSecret },
	"jwt-secret-is-base64":   func(d, s *Config) { d.JWTSecretIsBase64 = s.JWTSecretIsBase64 },
	"jwt-jwks-url":           func(d, s *Config) { d.JWTJWKSURL = s.JWTJWKSURL },
	"jwt-jwks-refresh":       func(d, s *Config) { d.JWTJWKSRefresh = s.JWTJWKSRefresh },
	"jwt-cache-max-entries":  func(d, s *Config) { d.JWTCacheMaxEntries = s.JWTCacheMaxEntries },
	"jwt-aud":                func(d, s *Config) { d.JWTAudience = s.JWTAudience },
	"jwt-iss":                func(d, s *Config) { d.JWTIssuers = s.JWTIssuers },
	"jwt-leeway":             func(d, s *Config) { d.JWTLeeway = s.JWTLeeway },
	"jwt-role-claim-key":     func(d, s *Config) { d.JWTRoleClaim = s.JWTRoleClaim },
	"server-rate-limit":      func(d, s *Config) { d.RateLimit = s.RateLimit },
	"server-rate-limit-anon": func(d, s *Config) { d.RateLimitAnon = s.RateLimitAnon },
	"server-rate-burst":      func(d, s *Config) { d.RateBurst = s.RateBurst },
	"server-max-concurrent":  func(d, s *Config) { d.MaxConcurrent = s.MaxConcurrent },
	"server-client-ip-header": func(d, s *Config) {
		d.ClientIPHeader = s.ClientIPHeader
	},
	"server-max-body-size":        func(d, s *Config) { d.ServerMaxBody = s.ServerMaxBody },
	"server-timing-enabled":       func(d, s *Config) { d.ServerTiming = s.ServerTiming },
	"server-cors-allowed-origins": func(d, s *Config) { d.CORSOrigins = s.CORSOrigins },
	"server-trace-header":         func(d, s *Config) { d.TraceHeader = s.TraceHeader },
	"server-etag":                 func(d, s *Config) { d.ETag = s.ETag },
	"client-error-verbosity":      func(d, s *Config) { d.ClientErrorVerbosity = s.ClientErrorVerbosity },
	"openapi-server-proxy-uri":    func(d, s *Config) { d.OpenAPIProxyURI = s.OpenAPIProxyURI },
	"openapi-mode":                func(d, s *Config) { d.OpenAPIMode = s.OpenAPIMode },
	"log-level":                   func(d, s *Config) { d.LogLevel = s.LogLevel },
	"log-query":                   func(d, s *Config) { d.LogQuery = s.LogQuery },
	"audit-log":                   func(d, s *Config) { d.AuditLog = s.AuditLog }, // reopened on SIGHUP
	"audit-log-reads":             func(d, s *Config) { d.AuditLogReads = s.AuditLogReads },
	"audit-log-claims":            func(d, s *Config) { d.AuditLogClaims = s.AuditLogClaims },
	"server-tls-cert":             func(d, s *Config) {}, // the files are read again on SIGHUP
	"server-tls-key":              func(d, s *Config) {},
}

// Reloadable reports whether a running server applies a change to the
// setting on SIGHUP.
func Reloadable(key string) bool { _, ok := reloadable[key]; return ok }

// Reloaded returns a copy of c with the reloadable settings taken from n,
// the names of those that changed, and the names of the changed settings
// that need a restart (whose values are kept). Secrets read from files
// ("@path") count as unchanged here; their files are read again anyway.
func (c *Config) Reloaded(n *Config) (out *Config, changed, restart []string) {
	cp := *c
	cp.effective = maps.Clone(c.effective)
	if cp.effective == nil { // a Config built in code, not loaded
		cp.effective = map[string]string{}
	}
	for k, nv := range n.effective {
		if ov, ok := c.effective[k]; ok && ov == nv {
			continue
		}
		if apply, ok := reloadable[k]; ok {
			apply(&cp, n)
			cp.effective[k] = nv
			changed = append(changed, k)
		} else {
			restart = append(restart, k)
		}
	}
	for k := range c.effective {
		if _, ok := n.effective[k]; !ok {
			restart = append(restart, k) // cannot happen: every setting is recorded
		}
	}
	cp.Warnings = n.Warnings
	slices.Sort(changed)
	slices.Sort(restart)
	return &cp, changed, restart
}
