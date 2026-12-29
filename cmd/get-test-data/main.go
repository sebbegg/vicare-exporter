// Command get-test-data fetches the features of your devices with the exporter's
// configuration and writes them, anonymized, to internal/collector/testdata as test data.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/monotek/vicare-exporter/internal/config"
	"github.com/monotek/vicare-exporter/internal/vicare"
)

const (
	testGatewayID = "123456789"
	testTimestamp = "2024-04-01T01:02:03.456Z"
)

func main() {
	dir := flag.String("dir", filepath.Join("internal", "collector", "testdata"), "directory to write the test data to")
	flag.Parse()
	if err := run(context.Background(), *dir); err != nil {
		fmt.Fprintln(os.Stderr, "get-test-data:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dir string) error {
	if dotenv, _, err := config.LoadDotEnv(); err != nil {
		return fmt.Errorf("loading %s: %w", dotenv, err)
	}
	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		return err
	}
	client := vicare.NewClient(vicare.Options{
		ClientID:  cfg.ClientID,
		Username:  cfg.Username,
		Password:  cfg.Password,
		TokenFile: cfg.TokenFile,
	})

	devices, err := client.Devices(ctx)
	if err != nil {
		return err
	}

	// installation IDs are replaced by 1, 2, ...
	installations := map[string]string{}
	data := map[string]map[string][]map[string]any{}
	gateways := map[[2]string]bool{}
	for _, d := range devices {
		gateway := [2]string{d.InstallationID, d.GatewaySerial}
		if gateways[gateway] {
			continue
		}
		gateways[gateway] = true

		var features []map[string]any
		if err := client.Get(ctx, vicare.GatewayFeaturesPath(d.InstallationID, d.GatewaySerial), &features); err != nil {
			return fmt.Errorf("fetching gateway %s: %w", d.GatewaySerial, err)
		}
		key, ok := installations[d.InstallationID]
		if !ok {
			key = strconv.Itoa(len(installations) + 1)
			installations[d.InstallationID] = key
			data[key] = map[string][]map[string]any{"data": {}}
		}
		data[key]["data"] = append(data[key]["data"], anonymize(features)...)
	}

	out, err := json.MarshalIndent(data, "", " ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, rand.Text()[:4]+"_data.json")
	if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Println("Wrote", path)
	return nil
}

func anonymize(features []map[string]any) []map[string]any {
	for _, f := range features {
		f["gatewayId"] = testGatewayID
		f["uri"] = "<unused>"
		f["timestamp"] = testTimestamp
		f["commands"] = map[string]any{}
		if name, _ := f["feature"].(string); strings.HasSuffix(name, "serial") {
			f["properties"] = map[string]any{}
		}
	}
	return features
}
