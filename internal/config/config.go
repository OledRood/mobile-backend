package config

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

type Database struct {
	PostgresURL   string
	RedisAddr     string
	RedisPassword string
}

type S3 struct {
	Endpoint        string
	Region          string
	Bucket          string
	AccessKeyID     string
	SecretAccessKey string
}

type Config struct {
	JobMaxAttempts   int
	LoginArgon2Slots int
	HTTP             struct {
		Host        string
		Port        string
		TLSCAFile   string
		TLSCertFile string
		TLSKeyFile  string
	}
	Database Database

	Session struct {
		TTL   time.Duration
		Store string
	}
	LoginRate struct {
		IPLimit   int
		UserLimit int
		Window    time.Duration
	}

	S3 S3

	AppEnv   string
	CacheURL string
}

func Load() (*Config, error) {
	return (ServiceSecrets{}).Load()
}

func (s ServiceSecrets) Load() (*Config, error) {
	config := &Config{}
	sessionTTL, err := getSessionTTL()

	if err != nil {
		return nil, err
	}
	config.Session.TTL = sessionTTL
	config.LoginRate.IPLimit, err = EnvInt("LOGIN_RATE_IP_LIMIT", 20, 1, math.MaxInt32)
	if err != nil {
		return nil, err
	}
	config.LoginRate.UserLimit, err = EnvInt("LOGIN_RATE_USERNAME_LIMIT", 5, 1, math.MaxInt32)
	if err != nil {
		return nil, err
	}
	windowSeconds, err := EnvInt("LOGIN_RATE_WINDOW_SECONDS", 60, 1, math.MaxInt32)
	if err != nil {
		return nil, err
	}
	config.LoginRate.Window = time.Duration(windowSeconds) * time.Second
	config.LoginArgon2Slots, err = EnvInt("LOGIN_ARGON2_SLOTS", 1, 1, math.MaxInt32)
	if err != nil {
		return nil, err
	}
	config.JobMaxAttempts, err = EnvInt("JOB_MAX_ATTEMPTS", 5, 1, 20)
	if err != nil {
		return nil, err
	}

	config.HTTP.Host = os.Getenv("APP_HOST")
	if config.HTTP.Host == "" {
		config.HTTP.Host = "0.0.0.0"
	}

	config.HTTP.Port = os.Getenv("APP_PORT")
	if config.HTTP.Port == "" {
		config.HTTP.Port = "8080"
	}
	config.HTTP.TLSCAFile = os.Getenv("TLS_CA_FILE")
	config.HTTP.TLSCertFile = os.Getenv("TLS_CERT_FILE")
	config.HTTP.TLSKeyFile = os.Getenv("TLS_KEY_FILE")

	config.AppEnv = os.Getenv("APP_ENV")
	if config.AppEnv == "" {
		config.AppEnv = "lab"
	}

	store := os.Getenv("SESSION_STORE")

	config.Session.Store = strings.TrimSpace(string(store))
	if config.Session.Store == "" {
		return nil, fmt.Errorf("empty session store data")
	}

	config.Database, err = s.loadDatabase()
	if err != nil {
		return nil, err
	}

	config.S3, err = s.loadS3()

	if err != nil {
		return nil, err
	}

	return config, nil

}

func getSessionTTL() (time.Duration, error) {
	value, ok := os.LookupEnv("SESSION_TTL_SECONDS")
	if !ok {
		return time.Hour, nil
	}

	seconds, err := strconv.ParseInt(value, 10, 64)
	if err != nil || seconds <= 0 || seconds > int64((1<<63-1)/int64(time.Second)) {
		return 0, fmt.Errorf("invalid SESSION_TTL_SECONDS: %q", value)
	}

	return time.Duration(seconds) * time.Second, nil
}

func (s ServiceSecrets) LoadAttachmentCleanup() (postgresURL string, objectStorage S3, err error) {
	postgresURL, err = s.LoadPostgresURL()
	if err != nil {
		return "", S3{}, err
	}
	objectStorage, err = s.loadS3()
	return postgresURL, objectStorage, err
}

func (s ServiceSecrets) LoadPostgresURL() (string, error) {
	return s.read("database_url", "DATABASE_URL_FILE")
}

func (s ServiceSecrets) loadDatabase() (Database, error) {
	postgresURL, err := s.LoadPostgresURL()
	if err != nil {
		return Database{}, err
	}
	db := Database{PostgresURL: postgresURL}

	redisData := os.Getenv("REDIS_ADDR")

	db.RedisAddr = strings.TrimSpace(string(redisData))

	if db.RedisAddr == "" {
		return db, fmt.Errorf("redis addres is empty")
	}

	if s.values != nil || os.Getenv("REDIS_PASSWORD_FILE") != "" {
		db.RedisPassword, err = s.read("redis_password", "REDIS_PASSWORD_FILE")
	}
	return db, err
}

func (s ServiceSecrets) loadS3() (S3, error) {
	s3 := S3{
		Endpoint: os.Getenv("S3_ENDPOINT"),
		Region:   os.Getenv("S3_REGION"),
		Bucket:   os.Getenv("S3_BUCKET"),
	}

	if s3.Endpoint == "" {
		return s3, fmt.Errorf("empty s3 endpoint")
	}
	if s3.Region == "" {
		return s3, fmt.Errorf("empty s3 region")
	}
	if s3.Bucket == "" {
		return s3, fmt.Errorf("emtpy s3 bucket")
	}
	var err error
	s3.AccessKeyID, err = s.read("s3_access_key_id", "S3_ACCESS_KEY_ID_FILE")
	if err != nil {
		return s3, err
	}
	s3.SecretAccessKey, err = s.read("s3_secret_access_key", "S3_SECRET_ACCESS_KEY_FILE")
	return s3, err
}
