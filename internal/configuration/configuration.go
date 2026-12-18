// Package configuration reads the command line and the environment.
package configuration

import (
	"cmp"
	"fmt"

	"github.com/alecthomas/kong"
)

const (
	defaultAPIAddress      = ":8080"
	defaultInternalAddress = ":9090"
)

// Config is the configuration of the serve command.
type Config struct {
	// APIAddress is the listen address of the public API, defaults to ":8080".
	APIAddress string `default:"${api_address}" env:"API_ADDRESS" help:"Listen address of the API."`
	// InternalAddress is the listen address of health and metrics, defaults to ":9090".
	InternalAddress string `default:"${internal_address}" env:"INTERNAL_ADDRESS" help:"Listen address of health and metrics."`
}

type commandLine struct {
	Serve Config `cmd:"" help:"Serve the API and the internal port."`
}

// Parse reads the serve command from the arguments. Flags take precedence over environment variables.
// --help prints the usage and ends the process.
// args: The arguments of the program, starting with the command.
func Parse(args []string) (*Config, error) {
	line := &commandLine{}
	parser, err := kong.New(line, kong.Name("flight-briefing-backend"), kong.Vars{
		"api_address":      defaultAPIAddress,
		"internal_address": defaultInternalAddress,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create the command line parser: %w", err)
	}
	if _, err = parser.Parse(args); err != nil {
		return nil, fmt.Errorf("failed to parse the command line: %w", err)
	}

	// kong takes a set but empty environment variable as the value, which counts as unset here
	config := line.Serve
	config.APIAddress = cmp.Or(config.APIAddress, defaultAPIAddress)
	config.InternalAddress = cmp.Or(config.InternalAddress, defaultInternalAddress)
	return &config, nil
}
