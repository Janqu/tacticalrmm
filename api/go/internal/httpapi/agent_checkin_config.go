package httpapi

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/url"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
)

type AgentCheckinConfig struct {
	Intervals                                                         map[string][2]int
	Jitter                                                            [2]int
	LimitData, InstallNushell, InstallDeno                            bool
	NushellVersion, NushellURL, DenoVersion, DenoURL, DenoPermissions string
}

func defaultAgentCheckinConfig() AgentCheckinConfig {
	return AgentCheckinConfig{Intervals: map[string][2]int{
		"hello": {30, 60}, "agentinfo": {200, 400}, "winsvc": {2400, 3000}, "pubip": {300, 500},
		"disks": {1000, 2000}, "sw": {2800, 3500}, "wmi": {3000, 4000},
	}, Jitter: [2]int{1, 60}}
}

// LoadAgentCheckinConfig accepts inclusive [min,max] JSON ranges (or min,max).
func LoadAgentCheckinConfig(getenv func(string) string) (*AgentCheckinConfig, error) {
	config := defaultAgentCheckinConfig()
	for key, bounds := range config.Intervals {
		if raw := getenv("CHECKIN_" + strings.ToUpper(key)); raw != "" {
			var err error
			bounds, err = parseCheckinRange(raw, false)
			if err != nil {
				return nil, err
			}
			config.Intervals[key] = bounds
		}
	}
	if raw := getenv("CHECK_INTERVAL_JITTER"); raw != "" {
		var err error
		config.Jitter, err = parseCheckinRange(raw, true)
		if err != nil {
			return nil, err
		}
	}
	for key, target := range map[string]*bool{"LIMIT_DATA": &config.LimitData, "INSTALL_NUSHELL": &config.InstallNushell, "INSTALL_DENO": &config.InstallDeno} {
		if raw := getenv(key); raw != "" {
			value, err := strconv.ParseBool(raw)
			if err != nil {
				return nil, errors.New("invalid agent checkin flag")
			}
			*target = value
		}
	}
	config.NushellVersion, config.NushellURL = getenv("INSTALL_NUSHELL_VERSION"), getenv("INSTALL_NUSHELL_URL")
	config.DenoVersion, config.DenoURL = getenv("INSTALL_DENO_VERSION"), getenv("INSTALL_DENO_URL")
	config.DenoPermissions = getenv("DENO_DEFAULT_PERMISSIONS")
	for _, raw := range []string{config.NushellURL, config.DenoURL} {
		if raw != "" {
			u, err := url.Parse(raw)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Fragment != "" {
				return nil, errors.New("invalid agent runtime download URL")
			}
		}
	}
	return &config, nil
}

func parseCheckinRange(raw string, zero bool) ([2]int, error) {
	if !strings.HasPrefix(strings.TrimSpace(raw), "[") {
		raw = "[" + raw + "]"
	}
	var values []int
	if json.Unmarshal([]byte(raw), &values) != nil || len(values) != 2 {
		return [2]int{}, errors.New("invalid agent checkin range")
	}
	minimum := 1
	if zero {
		minimum = 0
	}
	if values[0] < minimum || values[1] < values[0] || values[1] > 2147483647 {
		return [2]int{}, errors.New("invalid agent checkin range")
	}
	return [2]int{values[0], values[1]}, nil
}

func (s *Server) checkinConfig() AgentCheckinConfig {
	if s.AgentCheckin != nil {
		return *s.AgentCheckin
	}
	return defaultAgentCheckinConfig()
}

func randomCheckin(bounds [2]int) int { return bounds[0] + rand.IntN(bounds[1]-bounds[0]+1) }

func (s *Server) checkIntervalJitter() int { return randomCheckin(s.checkinConfig().Jitter) }

func (s *Server) agentCheckinPayload() fiber.Map {
	config := s.checkinConfig()
	permissions := config.DenoPermissions
	if permissions == "" {
		permissions = s.DenoDefaultPermissions
	}
	out := fiber.Map{"limit_data": config.LimitData, "install_nushell": config.InstallNushell, "install_deno": config.InstallDeno,
		"install_nushell_version": config.NushellVersion, "install_nushell_url": config.NushellURL,
		"install_deno_version": config.DenoVersion, "install_deno_url": config.DenoURL,
		"nushell_enable_config": s.NushellEnableConfig, "deno_default_permissions": permissions,
		// Telemetry runs on <id>.checkin; see agentbus.agentPublish.
		"telemetry_checkin_subject": true}
	// Older agents start an unconditional ticker; zero would crash their service.
	out["checkin_syncmesh"] = randomCheckin([2]int{800, 1200})
	for key, bounds := range config.Intervals {
		out["checkin_"+key] = randomCheckin(bounds)
	}
	return out
}
