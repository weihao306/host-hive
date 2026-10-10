package command

import (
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
	return rootCmd.Execute()
}

func serverCommand() *cobra.Command {
	var address, dataDir string
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Start the Host Hive HTTP server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
			logger.Info("starting Host Hive server", "address", address)
			//TODO
			return nil
		},
	}
	cmd.Flags().StringVar(&address, "address", "127.0.0.1:8080", "HTTP listen address")
	cmd.Flags().StringVar(&dataDir, "data-dir", "./data", "application data directory")
	return cmd
}
