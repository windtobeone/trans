package config

import (
	"os"
	"path/filepath"
	"strconv"
)

const (
	DefaultMaxFileSizeBytes  int64 = 20 * 1024 * 1024 * 1024 // 20 GiB
	DefaultChunkSizeBytes    int64 = 8 * 1024 * 1024         // 8 MiB
	DefaultMinFreeSpaceBytes int64 = 4 * 1024 * 1024 * 1024  // 4 GiB
)

// Config holds runtime configuration loaded from environment variables.
type Config struct {
	ListenAddr         string
	DataDir            string
	StaticDir          string
	MaxFileSizeBytes   int64
	ChunkSizeBytes     int64
	MinFreeSpaceBytes  int64
	UploadExpiryHours  int
	SessionExpiryHours int
	TLSMode            string
	AdminUser          string
	AdminPassword      string
}

// Load reads environment variables and applies safe defaults.
func Load() Config {
	dataDir := getEnv("TRANS_DATA_DIR", "/data")
	return Config{
		ListenAddr:         getEnv("TRANS_LISTEN_ADDR", ":8080"),
		DataDir:            dataDir,
		StaticDir:          getEnv("TRANS_STATIC_DIR", "./static"),
		MaxFileSizeBytes:   getEnvInt64("TRANS_MAX_FILE_SIZE_BYTES", DefaultMaxFileSizeBytes),
		ChunkSizeBytes:     getEnvInt64("TRANS_CHUNK_SIZE_BYTES", DefaultChunkSizeBytes),
		MinFreeSpaceBytes:  getEnvInt64("TRANS_MIN_FREE_BYTES", DefaultMinFreeSpaceBytes),
		UploadExpiryHours:  getEnvInt("TRANS_UPLOAD_EXPIRY_HOURS", 168),
		SessionExpiryHours: getEnvInt("TRANS_SESSION_EXPIRY_HOURS", 72),
		TLSMode:            getEnv("TRANS_TLS_MODE", "self_signed"),
		AdminUser:          getEnv("TRANS_ADMIN_USER", "admin"),
		AdminPassword:      os.Getenv("TRANS_ADMIN_PASSWORD"),
	}
}

// DBDir returns the directory for SQLite files.
func (c Config) DBDir() string {
	return filepath.Join(c.DataDir, "db")
}

// TmpDir returns the directory for in-progress chunked uploads.
func (c Config) TmpDir() string {
	return filepath.Join(c.DataDir, "tmp")
}

// FilesDir returns the directory for completed downloadable files.
func (c Config) FilesDir() string {
	return filepath.Join(c.DataDir, "files")
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt64(key string, fallback int64) int64 {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}
