package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const DefaultSpaceID = "default"

// MaxStorageMBLimit is the largest supported per-space storage quota in MB
// (1 PB in bytes). It keeps byte conversions well within int64.
const MaxStorageMBLimit int64 = 1 << 30

type SpaceConfig struct {
	ID                string `json:"id"`
	Password          string `json:"password"`
	APIToken          string `json:"apiToken,omitempty"`
	FileRetentionDays *int   `json:"fileRetentionDays,omitempty"`
	MaxStorageMB      *int64 `json:"maxStorageMB,omitempty"`
}

type Config struct {
	Port              string
	DataDir           string
	Password          string
	APIToken          string
	Spaces            []SpaceConfig
	MultiSpace        bool
	FileRetentionDays int
	MaxUploadMB       int64
	MaxBatchMB        int64
	MaxBatchUnlimited bool
	MaxStorageMB      int64
	SessionDays       int
	TrustProxy        bool
}

var spaceIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

func Load() (Config, error) {
	cfg := Config{
		Port:              envString("TOOKO_PORT", "8080"),
		DataDir:           envString("TOOKO_DATA_DIR", "./data"),
		Password:          os.Getenv("TOOKO_PASSWORD"),
		APIToken:          strings.TrimSpace(os.Getenv("TOOKO_API_TOKEN")),
		FileRetentionDays: envInt("TOOKO_FILE_RETENTION_DAYS", 7),
		MaxUploadMB:       int64(envInt("TOOKO_MAX_UPLOAD_MB", 256)),
		MaxStorageMB:      envInt64("TOOKO_MAX_STORAGE_MB", 0),
		SessionDays:       envInt("TOOKO_SESSION_DAYS", 0),
		TrustProxy:        envBool("TOOKO_TRUST_PROXY", false),
	}
	cfg.MaxBatchMB = cfg.MaxUploadMB * 4
	if rawBatch := strings.TrimSpace(os.Getenv("TOOKO_MAX_BATCH_MB")); rawBatch != "" {
		if parsed, err := strconv.ParseInt(rawBatch, 10, 64); err == nil && parsed >= 0 {
			cfg.MaxBatchMB = parsed
			cfg.MaxBatchUnlimited = parsed == 0
		} else {
			cfg.MaxBatchMB = envInt64("TOOKO_MAX_BATCH_MB", cfg.MaxBatchMB)
		}
	}
	if cfg.MaxUploadMB > 0 && cfg.MaxBatchMB > 0 && cfg.MaxBatchMB < cfg.MaxUploadMB {
		return Config{}, errors.New("TOOKO_MAX_BATCH_MB must be >= TOOKO_MAX_UPLOAD_MB")
	}
	if cfg.MaxStorageMB > MaxStorageMBLimit {
		return Config{}, fmt.Errorf("TOOKO_MAX_STORAGE_MB must be <= %d", MaxStorageMBLimit)
	}

	spaces, multiSpace, err := parseSpaces(os.Getenv("TOOKO_SPACES"), cfg.Password, cfg.APIToken)
	if err != nil {
		return Config{}, err
	}
	cfg.Spaces = spaces
	cfg.MultiSpace = multiSpace
	return cfg, nil
}

func parseSpaces(raw, defaultPassword, defaultAPIToken string) ([]SpaceConfig, bool, error) {
	single := []SpaceConfig{{
		ID:       DefaultSpaceID,
		Password: defaultPassword,
		APIToken: defaultAPIToken,
	}}

	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return single, false, nil
	}
	if !strings.HasPrefix(trimmed, "[") {
		return nil, false, errors.New("invalid TOOKO_SPACES: expected a JSON array")
	}

	keyDec := json.NewDecoder(strings.NewReader(trimmed))
	if err := checkDuplicateKeys(keyDec); err != nil {
		return nil, false, fmt.Errorf("invalid TOOKO_SPACES: %w", err)
	}
	if _, err := keyDec.Token(); !errors.Is(err, io.EOF) {
		return nil, false, errors.New("invalid TOOKO_SPACES: trailing data after JSON array")
	}

	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var parsed []SpaceConfig
	if err := dec.Decode(&parsed); err != nil {
		return nil, false, fmt.Errorf("invalid TOOKO_SPACES: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, false, errors.New("invalid TOOKO_SPACES: trailing data after JSON array")
	}
	if len(parsed) == 0 {
		return single, false, nil
	}

	if strings.TrimSpace(defaultPassword) == "" {
		return nil, false, errors.New("TOOKO_PASSWORD is required when TOOKO_SPACES is set")
	}

	spaces := make([]SpaceConfig, 0, len(parsed)+1)
	spaces = append(spaces, single[0])

	seenIDs := map[string]struct{}{DefaultSpaceID: {}}
	seenPasswords := map[string]struct{}{}
	seenTokens := map[string]struct{}{}
	if defaultPassword != "" {
		seenPasswords[defaultPassword] = struct{}{}
	}
	if defaultAPIToken != "" {
		seenTokens[defaultAPIToken] = struct{}{}
	}

	for _, entry := range parsed {
		if entry.ID == DefaultSpaceID {
			return nil, false, errors.New(`space id "default" is reserved`)
		}
		if !spaceIDPattern.MatchString(entry.ID) {
			return nil, false, fmt.Errorf("invalid space id %q: must match ^[a-z0-9][a-z0-9_-]{0,31}$", entry.ID)
		}
		if _, dup := seenIDs[entry.ID]; dup {
			return nil, false, fmt.Errorf("duplicate space id %q", entry.ID)
		}
		if strings.TrimSpace(entry.Password) == "" {
			return nil, false, fmt.Errorf("space %q: password is required", entry.ID)
		}
		if _, dup := seenPasswords[entry.Password]; dup {
			return nil, false, fmt.Errorf("space %q: duplicate password", entry.ID)
		}
		if entry.FileRetentionDays != nil && (*entry.FileRetentionDays < 0 || *entry.FileRetentionDays > 36500) {
			return nil, false, fmt.Errorf("space %q: fileRetentionDays must be between 0 and 36500", entry.ID)
		}
		if entry.MaxStorageMB != nil && (*entry.MaxStorageMB < 0 || *entry.MaxStorageMB > MaxStorageMBLimit) {
			return nil, false, fmt.Errorf("space %q: maxStorageMB must be between 0 and %d", entry.ID, MaxStorageMBLimit)
		}

		apiToken := strings.TrimSpace(entry.APIToken)
		if apiToken != "" {
			if _, dup := seenTokens[apiToken]; dup {
				return nil, false, fmt.Errorf("space %q: duplicate API token", entry.ID)
			}
			seenTokens[apiToken] = struct{}{}
		}

		seenIDs[entry.ID] = struct{}{}
		seenPasswords[entry.Password] = struct{}{}
		spaces = append(spaces, SpaceConfig{
			ID:                entry.ID,
			Password:          entry.Password,
			APIToken:          apiToken,
			FileRetentionDays: entry.FileRetentionDays,
			MaxStorageMB:      entry.MaxStorageMB,
		})
	}

	return spaces, true, nil
}

// BaseSpacePolicy returns the per-space retention and storage quota configured
// in TOOKO_SPACES, falling back to the global defaults when an override is
// omitted. The boolean reports whether spaceID is a known configured space.
func (c Config) BaseSpacePolicy(spaceID string) (fileRetentionDays int, maxStorageMB int64, ok bool) {
	fileRetentionDays = c.FileRetentionDays
	maxStorageMB = c.MaxStorageMB
	for _, sp := range c.Spaces {
		if sp.ID != spaceID {
			continue
		}
		if sp.FileRetentionDays != nil {
			fileRetentionDays = *sp.FileRetentionDays
		}
		if sp.MaxStorageMB != nil {
			maxStorageMB = *sp.MaxStorageMB
		}
		return fileRetentionDays, maxStorageMB, true
	}
	if spaceID == DefaultSpaceID {
		return fileRetentionDays, maxStorageMB, true
	}
	return fileRetentionDays, maxStorageMB, false
}

// checkDuplicateKeys walks a JSON value token by token and rejects objects
// containing duplicate keys, which encoding/json otherwise silently accepts.
func checkDuplicateKeys(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyTok.(string)
			if !ok {
				return errors.New("object key must be a string")
			}
			if _, dup := seen[key]; dup {
				return errors.New("duplicate key in space config")
			}
			seen[key] = struct{}{}
			if err := checkDuplicateKeys(dec); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	case '[':
		for dec.More() {
			if err := checkDuplicateKeys(dec); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	default:
		return nil
	}
}

func envString(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

func envInt64(key string, fallback int64) int64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}
