package config

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// processKeys are settings of the whole process: the listeners, the admin
// server, logging and tracing. A [database] section can't set them.
var processKeys = map[string]bool{
	"server-host": true, "server-port": true, "server-unix-socket": true, "server-unix-socket-mode": true,
	"server-reuseport": true, "server-tls-cert": true, "server-tls-key": true, "server-request-timeout": true,
	"admin-server-host": true, "admin-server-port": true, "admin-server-token": true,
	"admin-server-unix-socket": true, "admin-server-unix-socket-mode": true, "admin-pprof": true,
	"log-level": true, "otel-traces-endpoint": true, "otel-traces-sample-ratio": true, "otel-service-name": true,
}

// ProcessKey reports whether a setting applies to the whole process rather
// than to one database.
func ProcessKey(key string) bool { return processKeys[key] }

var dbNameRE = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

// validDBName: the name is the path prefix and part of environment variable
// names (FBREST_<NAME>__DB_URI), so lower-case letters, digits and single
// underscores.
func validDBName(n string) bool { return len(n) <= 63 && dbNameRE.MatchString(n) }

// dbEnv is the environment variable of a setting for one database:
// FBREST_DB_URI for "sales" is FBREST_SALES__DB_URI.
func dbEnv(name, env string) string {
	return "FBREST_" + strings.ToUpper(name) + "__" + strings.TrimPrefix(env, "FBREST_")
}

// multiTop names the shared part of a configuration with databases while it
// is built: it needs no db-uri of its own.
const multiTop = "\x00"

// envDatabases finds the databases named by environment variables
// (FBREST_<NAME>__<SETTING>); build reads their values.
func envDatabases() map[string]map[string]string {
	known := map[string]string{} // FBREST_DB_URI -> db-uri
	for k, env := range keys {
		known[env] = k
	}
	out := map[string]map[string]string{}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		rest, ok := strings.CutPrefix(k, "FBREST_")
		if !ok {
			continue
		}
		upper, setting, ok := strings.Cut(rest, "__")
		if !ok {
			continue
		}
		name := strings.ToLower(upper)
		env := "FBREST_" + setting
		if key, isKey := known[env]; !isKey || !validDBName(name) || processKeys[key] {
			continue // reported by -check (unknownDBEnv)
		}
		if out[name] == nil {
			out[name] = map[string]string{}
		}
	}
	return out
}

// UnusedDBEnv lists FBREST_<NAME>__<SETTING> variables that set nothing: an
// unknown setting, an invalid name, or a setting of the whole process.
func UnusedDBEnv() []string {
	known := map[string]string{}
	for k, env := range keys {
		known[env] = k
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		rest, ok := strings.CutPrefix(k, "FBREST_")
		if !ok {
			continue
		}
		upper, setting, ok := strings.Cut(rest, "__")
		if !ok {
			continue
		}
		if key, isKey := known["FBREST_"+setting]; !isKey || !validDBName(strings.ToLower(upper)) || processKeys[key] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// buildMulti builds the configuration of several databases: the shared part,
// holding the process settings, and one Config per section.
func buildMulti(vals map[string]string, sections map[string]map[string]string, order, warnings []string) (*Config, error) {
	top, err := build(vals, nil, multiTop, nil)
	if err != nil {
		return nil, err
	}
	if top.DBURI != "" {
		return nil, fmt.Errorf("db-uri is set outside the [database] sections: with sections, each database sets its own db-uri")
	}
	top.Warnings = warnings
	byMessage := map[string][]string{}
	var messages []string
	for _, name := range order {
		c, err := build(vals, sections[name], name, nil)
		if err != nil {
			return nil, fmt.Errorf("[%s] %w", name, err)
		}
		c.Name, c.BasePath = name, "/"+name
		// the process settings come from the shared part
		c.copyProcess(top)
		top.Databases = append(top.Databases, c)
		for _, w := range c.Warnings {
			if byMessage[w] == nil {
				messages = append(messages, w)
			}
			byMessage[w] = append(byMessage[w], name)
		}
	}
	for _, w := range messages {
		top.Warnings = append(top.Warnings, "["+strings.Join(byMessage[w], ", ")+"] "+w)
	}
	return top, nil
}

// copyProcess takes the settings of the whole process from top.
func (c *Config) copyProcess(top *Config) {
	c.ServerHost, c.ServerPort, c.UnixSocket, c.UnixSocketMode = top.ServerHost, top.ServerPort, top.UnixSocket, top.UnixSocketMode
	c.ReusePort, c.TLSCert, c.TLSKey, c.ServerTimeout = top.ReusePort, top.TLSCert, top.TLSKey, top.ServerTimeout
	c.AdminHost, c.AdminPort, c.AdminToken = top.AdminHost, top.AdminPort, top.AdminToken
	c.AdminUnixSocket, c.AdminUnixSocketMode, c.AdminPprof = top.AdminUnixSocket, top.AdminUnixSocketMode, top.AdminPprof
	c.LogLevel = top.LogLevel
	c.OTelEndpoint, c.OTelHeaders, c.OTelSampleRatio, c.OTelServiceName = top.OTelEndpoint, top.OTelHeaders, top.OTelSampleRatio, top.OTelServiceName
}

// Database returns the database named name, or nil.
func (c *Config) Database(name string) *Config {
	for _, d := range c.Databases {
		if d.Name == name {
			return d
		}
	}
	return nil
}

// dumpMulti prints the process settings, then each database's own.
func (c *Config) dumpMulti() string {
	var sb strings.Builder
	writeKeys(&sb, c.effective, func(k string) bool { return processKeys[k] })
	for _, d := range c.Databases {
		fmt.Fprintf(&sb, "\n[%s]\n", d.Name)
		writeKeys(&sb, d.effective, func(k string) bool { return !processKeys[k] })
	}
	return sb.String()
}

func writeKeys(sb *strings.Builder, effective map[string]string, keep func(string) bool) {
	names := make([]string, 0, len(effective))
	for k := range effective {
		if keep(k) {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	for _, k := range names {
		v := effective[k]
		switch {
		case k == "db-uri" || k == "db-uri-read":
			v = RedactURI(v)
		case secretKeys[k] && v != "" && !strings.HasPrefix(v, "@"):
			v = "***"
		}
		fmt.Fprintf(sb, "%s = %s\n", k, strconv.Quote(v))
	}
}
