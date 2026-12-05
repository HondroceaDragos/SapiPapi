package sim

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// MapSpec holds a parsed Spice Rush map ready for simulation.
type MapSpec struct {
	Name      string
	Zones     []ZoneSpec
	Stores    []StoreSpec
	Suppliers []SupplierSpec
}

type ZoneSpec struct {
	ID         int64
	Name       string   `yaml:"name"`
	Population int      `yaml:"population"`
	Stores     []string `yaml:"stores"`
	StoreIDs   []int64
}

type StoreSpec struct {
	ID            int64
	Name          string `yaml:"name"`
	ShelfCapacity int    `yaml:"shelfCapacity"`
}

type SupplierSpec struct {
	ID              int64
	Name            string `yaml:"name"`
	ProductCategory string `yaml:"productCategory"`
	QualityTier     string `yaml:"qualityTier"`
	PricePerUnit    int64  `yaml:"pricePerUnit"`
	CapacityPerTick int    `yaml:"capacityPerTick"`
}

type zonesFile struct {
	Zones []ZoneSpec `yaml:"zones"`
}

type storesFile struct {
	Stores []StoreSpec `yaml:"stores"`
}

type suppliersFile struct {
	Suppliers []SupplierSpec `yaml:"suppliers"`
}

// LoadMap loads a MapSpec from either a directory containing zones.yaml/stores.yaml/suppliers.yaml
// or a .zip archive containing those files.
func LoadMap(path string) (*MapSpec, error) {
	var zonesRaw, storesRaw, supRaw []byte
	var err error
	name := strings.TrimSuffix(filepath.Base(path), ".zip")

	if strings.HasSuffix(strings.ToLower(path), ".zip") {
		zr, zErr := zip.OpenReader(path)
		if zErr != nil {
			return nil, fmt.Errorf("open zip %s: %w", path, zErr)
		}
		defer zr.Close()
		for _, f := range zr.File {
			base := filepath.Base(f.Name)
			if base != "zones.yaml" && base != "stores.yaml" && base != "suppliers.yaml" {
				continue
			}
			rc, oErr := f.Open()
			if oErr != nil {
				return nil, oErr
			}
			data, rErr := io.ReadAll(rc)
			rc.Close()
			if rErr != nil {
				return nil, rErr
			}
			switch base {
			case "zones.yaml":
				zonesRaw = data
			case "stores.yaml":
				storesRaw = data
			case "suppliers.yaml":
				supRaw = data
			}
		}
	} else {
		if zonesRaw, err = os.ReadFile(filepath.Join(path, "zones.yaml")); err != nil {
			return nil, err
		}
		if storesRaw, err = os.ReadFile(filepath.Join(path, "stores.yaml")); err != nil {
			return nil, err
		}
		if supRaw, err = os.ReadFile(filepath.Join(path, "suppliers.yaml")); err != nil {
			return nil, err
		}
	}

	var zf zonesFile
	var sf storesFile
	var supf suppliersFile
	if err := yaml.Unmarshal(zonesRaw, &zf); err != nil {
		return nil, fmt.Errorf("parse zones.yaml (%s): %w", path, err)
	}
	if err := yaml.Unmarshal(storesRaw, &sf); err != nil {
		return nil, fmt.Errorf("parse stores.yaml (%s): %w", path, err)
	}
	if err := yaml.Unmarshal(supRaw, &supf); err != nil {
		return nil, fmt.Errorf("parse suppliers.yaml (%s): %w", path, err)
	}

	storeByName := make(map[string]int64, len(sf.Stores))
	for i := range sf.Stores {
		sf.Stores[i].ID = int64(i + 1)
		storeByName[sf.Stores[i].Name] = sf.Stores[i].ID
	}
	for i := range zf.Zones {
		zf.Zones[i].ID = int64(i + 1)
		for _, sname := range zf.Zones[i].Stores {
			if sid, ok := storeByName[sname]; ok {
				zf.Zones[i].StoreIDs = append(zf.Zones[i].StoreIDs, sid)
			}
		}
	}
	for i := range supf.Suppliers {
		supf.Suppliers[i].ID = int64(i + 1)
	}

	return &MapSpec{
		Name:      name,
		Zones:     zf.Zones,
		Stores:    sf.Stores,
		Suppliers: supf.Suppliers,
	}, nil
}
