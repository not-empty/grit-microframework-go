package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/not-empty/grit-microframework-go/app/config"
	"github.com/not-empty/grit-microframework-go/app/helper"

	appctx "github.com/not-empty/grit-microframework-go/app/context"

	"github.com/not-empty/jwt-manager-go-lib"
)

type TokenConfig struct {
	Secret  string `json:"secret"`
	Context string `json:"context"`
}

const (
	EnvTokensKey        = "AUTH_TOKENS"
	EnvTokenPrefix      = "AUTH_TOKEN_"
	DefaultTokenContext = "general"
)

type AuthController struct {
	Config            map[string]TokenConfig
	ConfigPath        string
	JWTManagerFactory func(secret, context string, expire, renew int64) jwt_manager.Manager
	GenerateOverride  func(w http.ResponseWriter, r *http.Request) error

	loadOnce sync.Once
	loadErr  error
}

func NewAuthController(configPath string) *AuthController {
	if configPath == "" {
		configPath = "config/tokens.json"
	}

	return &AuthController{
		Config:            make(map[string]TokenConfig),
		ConfigPath:        configPath,
		JWTManagerFactory: jwt_manager.NewJwtManager,
	}
}

func (ac *AuthController) LoadTokenConfig() {
	if err := ac.ensureLoaded(); err != nil {
		panic(err.Error())
	}
}

func (ac *AuthController) ensureLoaded() error {
	ac.loadOnce.Do(func() {
		ac.loadErr = ac.loadTokens()
	})
	return ac.loadErr
}

func (ac *AuthController) loadTokens() error {
	if len(ac.Config) > 0 {
		return ValidateTokenConfig(ac.Config)
	}

	tokens, err := ac.loadTokensFromFile()
	if err != nil {
		return err
	}

	envTokens, err := LoadTokensFromEnv()
	if err != nil {
		return err
	}
	for name, cfg := range envTokens {
		tokens[name] = cfg
	}

	if len(tokens) == 0 {
		return fmt.Errorf("No auth tokens configured: provide %s or set %s", ac.ConfigPath, EnvTokensKey)
	}
	if err := ValidateTokenConfig(tokens); err != nil {
		return err
	}

	ac.Config = tokens
	return nil
}

func ValidateTokenConfig(tokens map[string]TokenConfig) error {
	for name, token := range tokens {
		if name == "" || strings.TrimSpace(name) != name {
			return fmt.Errorf("Auth token names cannot be empty or have surrounding whitespace")
		}
		if config.IsUnsafeSecret(token.Secret) {
			return fmt.Errorf("Auth token %q must have a non-placeholder secret", name)
		}
		if strings.TrimSpace(token.Context) == "" {
			return fmt.Errorf("Auth token %q must have a context", name)
		}
	}
	return nil
}

func (ac *AuthController) loadTokensFromFile() (map[string]TokenConfig, error) {
	tokens := make(map[string]TokenConfig)

	path := ac.ConfigPath
	if !filepath.IsAbs(path) {
		root, err := helper.GetProjectRoot()
		if err != nil {
			return nil, fmt.Errorf("Could not find project root: %s", err.Error())
		}
		path = filepath.Join(root, path)
	}

	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return tokens, nil
		}
		return nil, fmt.Errorf("Could not open tokens config: %s", err.Error())
	}
	defer file.Close()

	if err := json.NewDecoder(file).Decode(&tokens); err != nil {
		return nil, fmt.Errorf("Could not decode tokens config: %s", err.Error())
	}
	return tokens, nil
}

func LoadTokensFromEnv() (map[string]TokenConfig, error) {
	tokens := make(map[string]TokenConfig)

	for _, name := range config.GetEnvList(EnvTokensKey) {
		key := EnvTokenPrefix + TokenEnvName(name)

		secret := os.Getenv(key + "_SECRET")
		if secret == "" {
			return nil, fmt.Errorf("Token %q is listed in %s but %s_SECRET is not set", name, EnvTokensKey, key)
		}

		tokens[name] = TokenConfig{
			Secret:  secret,
			Context: config.GetEnvStr(key+"_CONTEXT", DefaultTokenContext),
		}
	}
	return tokens, nil
}

func TokenEnvName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	return b.String()
}

func (ac *AuthController) Generate(w http.ResponseWriter, r *http.Request) {
	var err error
	if ac.GenerateOverride != nil {
		err = ac.GenerateOverride(w, r)
	} else {
		err = func() error {
			var req struct {
				Token  string `json:"token"`
				Secret string `json:"secret"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				helper.JSONError(w, http.StatusBadRequest, "Invalid JSON", err)
				return nil
			}

			if err := ac.ensureLoaded(); err != nil {
				return err
			}

			cfg, ok := ac.Config[req.Token]
			if !ok || cfg.Secret != req.Secret {
				helper.JSONErrorSimple(w, http.StatusUnauthorized, "Invalid credentials")
				return nil
			}

			jwtSecret := config.AppConfig.JwtAppSecret
			expire := config.AppConfig.JwtExpire
			renew := config.AppConfig.JwtRenew

			jwtMgr := ac.JWTManagerFactory(jwtSecret, cfg.Context, expire, renew)
			token := jwtMgr.Generate(cfg.Context, "api", map[string]interface{}{})
			expires := time.Now().Add(time.Duration(expire) * time.Second).Format("2006-01-02 15:04:05")

			w.Header().Set("X-Token", token)
			w.Header().Set("X-Expires", expires)
			if reqID, ok := r.Context().Value(appctx.RequestIDKey).(string); ok {
				w.Header().Set("X-Request-ID", reqID)
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		}()
	}
	if err != nil {
		helper.JSONError(w, http.StatusInternalServerError, "Auth error", err)
	}
}
