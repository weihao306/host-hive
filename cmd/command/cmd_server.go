package command

import (
	"host-hive/internal/server"
	"log/slog"

	"github.com/spf13/cobra"
)

func Execute() error {
	rootCmd := &cobra.Command{
		Use:           "host-hive",
		Short:         "Host Hive server management console",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	rootCmd.AddCommand(serverCommand())
	rootCmd.AddCommand(agentCommand())
	rootCmd.AddCommand(authCommand())
	return rootCmd.Execute()
}

func serverCommand() *cobra.Command {
	var address, databasePath, nginxConfigDir string
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Start the Host Hive HTTP server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
			logger.Info("starting Host Hive server", "address", address)
			if err := server.NewHandler(address, databasePath, nginxConfigDir, logger); err != nil {
				logger.Error("server stopped", "error", err)
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&address, "address", "127.0.0.1:8080", "HTTP listen address")
	cmd.Flags().StringVar(&databasePath, "database", "data/host-hive.db", "SQLite database file path")
	cmd.Flags().StringVar(&nginxConfigDir, "nginx-config-dir", "/etc/nginx/conf.d", "Nginx configuration directory")
	return cmd
}
