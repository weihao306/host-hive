package command

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/titanous/json5"

	"host-hive/internal/agent"
	hostinfo "host-hive/internal/system/host"
)

func agentCommand() *cobra.Command {
	var serverURL, enrollmentToken, name, configPath string
	cmd := &cobra.Command{
		Use: "agent", Short: "Run Host Hive as a managed host agent",
		RunE: func(cmd *cobra.Command, _ []string) error {
			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
			ctx, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			if configPath != "" {
				data, err := os.ReadFile(configPath)
				if err == nil {
					var settings agent.Config
					if err := json5.Unmarshal(data, &settings); err != nil {
						return fmt.Errorf("decode agent config: %w", err)
					}
					if !cmd.Flags().Changed("server") {
						serverURL = settings.Server
					}
					if !cmd.Flags().Changed("token") {
						enrollmentToken = settings.Token
					}
					if !cmd.Flags().Changed("name") {
						name = settings.Name
					}
				} else if !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("read agent config: %w", err)
				}
			}
			return agent.Run(ctx, serverURL, enrollmentToken, name, configPath, logger, hostinfo.LocalNode)
		},
	}
	cmd.Flags().StringVar(&serverURL, "server", "", "Host Hive server base URL")
	cmd.Flags().StringVar(&enrollmentToken, "token", "", "one-time enrollment token (first run only)")
	cmd.Flags().StringVar(&name, "name", "", "display name for this node (defaults to hostname)")
	cmd.Flags().StringVar(&configPath, "config", "/etc/host-hive/agent.json", "agent credential configuration file")
	return cmd
}
