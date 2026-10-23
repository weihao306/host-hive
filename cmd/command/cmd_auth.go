package command

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"host-hive/internal/storage"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func authCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "auth", Short: "Manage the Host Hive administrator credentials"}
	cmd.AddCommand(authChangeCommand(), authResetCommand())
	return cmd
}

func openAuthStore(path string) (*storage.Store, error) { return storage.Open(path) }

func authChangeCommand() *cobra.Command {
	var databasePath string
	cmd := &cobra.Command{Use: "change", Short: "Change administrator credentials", RunE: func(cmd *cobra.Command, _ []string) error {
		store, err := openAuthStore(databasePath)
		if err != nil {
			return err
		}
		defer store.Close()
		reader := bufio.NewReader(cmd.InOrStdin())
		username, err := prompt(reader, cmd, "Current username: ")
		if err != nil {
			return err
		}
		current, err := readSecret(reader, cmd, "Current password: ")
		if err != nil {
			return err
		}
		if err := store.Authenticate(context.Background(), username, current); err != nil {
			return fmt.Errorf("authentication failed")
		}
		newUsername, err := prompt(reader, cmd, "New username (8 letters/digits): ")
		if err != nil {
			return err
		}
		newPassword, err := readSecret(reader, cmd, "New password (16 letters/digits): ")
		if err != nil {
			return err
		}
		if err := validateCredentialInput(newUsername, newPassword); err != nil {
			return err
		}
		confirmation, err := readSecret(reader, cmd, "Confirm new password: ")
		if err != nil {
			return err
		}
		if confirmation != newPassword {
			return fmt.Errorf("new passwords do not match")
		}
		if err := store.ChangeAuth(context.Background(), newUsername, newPassword); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Credentials updated.")
		return nil
	}}
	cmd.Flags().StringVar(&databasePath, "database", "data/host-hive.db", "SQLite database file path")
	return cmd
}

func authResetCommand() *cobra.Command {
	var databasePath string
	cmd := &cobra.Command{Use: "reset", Short: "Reset administrator credentials", RunE: func(cmd *cobra.Command, _ []string) error {
		store, err := openAuthStore(databasePath)
		if err != nil {
			return err
		}
		defer store.Close()
		username, password, err := store.ResetAuth(context.Background())
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Host Hive administrator credentials (save now; shown once)\nUsername: %s\nPassword: %s\n", username, password)
		return err
	}}
	cmd.Flags().StringVar(&databasePath, "database", "data/host-hive.db", "SQLite database file path")
	return cmd
}

func prompt(reader *bufio.Reader, cmd *cobra.Command, label string) (string, error) {
	_, _ = fmt.Fprint(cmd.OutOrStdout(), label)
	value, err := reader.ReadString('\n')
	if err != nil && len(value) == 0 {
		return "", err
	}
	return strings.TrimSpace(value), nil
}

// readSecret 在终端下关闭回显；从管道读取时退回普通行读取，便于脚本使用。
func readSecret(reader *bufio.Reader, cmd *cobra.Command, label string) (string, error) {
	_, _ = fmt.Fprint(cmd.OutOrStdout(), label)
	if file, ok := cmd.InOrStdin().(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		value, err := term.ReadPassword(int(file.Fd()))
		_, _ = fmt.Fprintln(cmd.OutOrStdout())
		return string(value), err
	}
	value, err := reader.ReadString('\n')
	return strings.TrimSpace(value), err
}

func validateCredentialInput(username, password string) error {
	valid := func(value string, length int) bool {
		if len(value) != length {
			return false
		}
		for _, c := range value {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
				return false
			}
		}
		return true
	}
	if !valid(username, 8) {
		return fmt.Errorf("username must be 8 ASCII letters or digits")
	}
	if !valid(password, 16) {
		return fmt.Errorf("password must be 16 ASCII letters or digits")
	}
	return nil
}
