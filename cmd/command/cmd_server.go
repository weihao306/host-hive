package command

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/spf13/cobra"
	"github.com/titanous/json5"

	"host-hive/internal/server"
)

// Build metadata is injected at link time by the packaging build.
var (
	version   = "dev"
	commit    = "unknown"
	buildDate = "unknown"
)

func Execute() error {
	rootCmd := &cobra.Command{
		Use:           "host-hive",
		Short:         "Host Hive server management console",
		Version:       fmt.Sprintf("%s (commit %s, built %s)", version, commit, buildDate),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	rootCmd.AddCommand(serverCommand())
	rootCmd.AddCommand(agentCommand())
	rootCmd.AddCommand(authCommand())
	return rootCmd.Execute()
}

func serverCommand() *cobra.Command {
	var address, databasePath, nginxConfigDir, configPath string
	var allowInsecureAgentConnections bool
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Start the Host Hive HTTP server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			settings := serverSettings{Address: "127.0.0.1:8080", Database: "data/host-hive.db"}
			if configPath != "" {
				data, err := os.ReadFile(configPath)
				if err != nil {
					return fmt.Errorf("read server config: %w", err)
				}
				if err := json5.Unmarshal(data, &settings); err != nil {
					return fmt.Errorf("decode server config: %w", err)
				}
			}
			defaults := serverSettings{Address: "127.0.0.1:8080", Database: "data/host-hive.db"}
			if settings.Address == "" {
				settings.Address = defaults.Address
			}
			if settings.Database == "" {
				settings.Database = defaults.Database
			}
			if cmd.Flags().Changed("address") {
				settings.Address = address
			}
			if cmd.Flags().Changed("database") {
				settings.Database = databasePath
			}
			if cmd.Flags().Changed("nginx-config-dir") {
				settings.NginxConfigDir = nginxConfigDir
			}
			if cmd.Flags().Changed("allow-insecure-agent-connections") {
				settings.AllowInsecureAgentConnections = allowInsecureAgentConnections
			}
			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
			logger.Info("starting Host Hive server", "address", settings.Address)
			if err := server.NewHandlerWithOptions(settings.Address, settings.Database, settings.NginxConfigDir, logger, server.HandlerOptions{AllowInsecureAgentConnections: settings.AllowInsecureAgentConnections}); err != nil {
				logger.Error("server stopped", "error", err)
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "", "server JSON5 configuration file")
	cmd.Flags().StringVar(&address, "address", "", "HTTP listen address (overrides config)")
	cmd.Flags().StringVar(&databasePath, "database", "", "SQLite database file path (overrides config)")
	cmd.Flags().StringVar(&nginxConfigDir, "nginx-config-dir", "", "Nginx website config directory (default: detect from nginx -V and included directories; overrides config)")
	cmd.Flags().BoolVar(&allowInsecureAgentConnections, "allow-insecure-agent-connections", false, "allow Agent WS connections over HTTP (development only; overrides config)")
	return cmd
}

type serverSettings struct {
	Address                       string `json:"address"`
	Database                      string `json:"database"`
	NginxConfigDir                string `json:"nginx_config_dir"`
	AllowInsecureAgentConnections bool   `json:"allow_insecure_agent_connections"`
}
