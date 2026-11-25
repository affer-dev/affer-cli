package ai

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/affer-dev/affer/internal/schema"
)

// catalogTTL is how long a saved catalog stays fresh.
const catalogTTL = 12 * time.Hour

type catalogFile struct {
	UpdatedAt int64                        `json:"updatedAt"`
	Prices    map[string]schema.ModelPrice `json:"prices"`
}

// LoadCatalog reads dataDir/model-catalog.json, returning nil when the file
// is missing, corrupt or older than the 12h TTL.
func LoadCatalog(dataDir string) map[string]schema.ModelPrice {
	if dataDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "model-catalog.json"))
	if err != nil {
		return nil
	}
	var cf catalogFile
	if err := json.Unmarshal(raw, &cf); err != nil {
		return nil
	}
	if cf.UpdatedAt <= 0 || time.Since(time.Unix(cf.UpdatedAt, 0)) > catalogTTL {
		return nil
	}
	if len(cf.Prices) == 0 {
		return nil
	}
	return cf.Prices
}

// SaveCatalog writes the price map to dataDir/model-catalog.json atomically.
func SaveCatalog(dataDir string, prices map[string]schema.ModelPrice) error {
	if dataDir == "" {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	cf := catalogFile{UpdatedAt: time.Now().Unix(), Prices: prices}
	raw, err := json.Marshal(cf)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dataDir, "model-catalog-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, filepath.Join(dataDir, "model-catalog.json"))
}
