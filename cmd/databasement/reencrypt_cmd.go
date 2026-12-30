package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"databasement/internal/config"
	"databasement/internal/cryptox"
	"databasement/internal/store"
)

func printReencryptSecretsUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: databasement reencrypt-secrets [--check] [--previous-key <key>]...")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Re-encrypts every stored credential with the current application key after")
	fmt.Fprintln(w, "a key rotation. Values already readable with the current key are left alone,")
	fmt.Fprintln(w, "values encrypted with a previous key are re-encrypted with the current key,")
	fmt.Fprintln(w, "and values no key can decrypt are left unchanged and make the command fail.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "The current key is DATABASEMENT_APP_KEY or <data dir>/app.key. Previous keys")
	fmt.Fprintln(w, "come from --previous-key flags and/or the comma-separated")
	fmt.Fprintln(w, "DATABASEMENT_APP_PREVIOUS_KEYS environment variable.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Options:")
	fmt.Fprintln(w, "  --check               Report values that still need a previous key without changing them")
	fmt.Fprintln(w, "  --previous-key <key>  A previous application key (repeatable, comma-separated)")
	fmt.Fprintln(w, "  --old-key <key>       Alias for --previous-key")
	fmt.Fprintln(w, "  --help                Show this help")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Runs without starting the HTTP server, workers or scheduler.")
}

type reencryptCommandOptions struct {
	check        bool
	previousKeys []string
}

func splitKeyValues(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseReencryptOptions(args []string) (reencryptCommandOptions, error) {
	var opts reencryptCommandOptions
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--help" || arg == "-h" {
			return opts, errHelp
		}
		if arg == "--check" {
			opts.check = true
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		switch name {
		case "--previous-key", "--old-key", "--previous-keys":
			if !hasValue {
				if i+1 >= len(args) {
					return opts, fmt.Errorf("option %s requires a value", name)
				}
				i++
				value = args[i]
			}
			values := splitKeyValues(value)
			if len(values) == 0 {
				return opts, fmt.Errorf("option %s requires a non-empty value", name)
			}
			opts.previousKeys = append(opts.previousKeys, values...)
		default:
			return opts, fmt.Errorf("unknown option %q for reencrypt-secrets", arg)
		}
	}
	return opts, nil
}

// runReencryptSecrets opens the store directly and re-encrypts every stored
// secret with the current app key, decrypting stale values with the supplied
// previous keys.
func runReencryptSecrets(cfg *config.Config, opts reencryptCommandOptions, stdout io.Writer) error {
	keyPath := filepath.Join(cfg.DataDir, "app.key")
	key, err := cryptox.LoadKeyMaterial(cfg.AppKey, keyPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("no current application key found: set DATABASEMENT_APP_KEY or create %s", keyPath)
		}
		return err
	}
	current, err := cryptox.NewCipher(key)
	if err != nil {
		return err
	}

	rawPrevious := append([]string{}, cfg.PreviousAppKeys...)
	rawPrevious = append(rawPrevious, opts.previousKeys...)
	previous := make([]*cryptox.Cipher, 0, len(rawPrevious))
	for _, value := range rawPrevious {
		cipher, err := cryptox.CipherFromValue(value)
		if err != nil {
			return fmt.Errorf("invalid previous key: %w", err)
		}
		previous = append(previous, cipher)
	}

	st, err := store.Open(cfg.DBPath, current)
	if err != nil {
		return err
	}
	defer st.Close()

	report, err := st.ReencryptSecrets(previous, opts.check)
	if err != nil {
		return err
	}
	printReencryptReport(stdout, report, opts.check)

	if report.Unreadable > 0 {
		return fmt.Errorf("%d value(s) cannot be decrypted with the current key or the supplied previous keys and were left unchanged; add the key that encrypted them with --previous-key or DATABASEMENT_APP_PREVIOUS_KEYS, or re-enter those credentials", report.Unreadable)
	}
	if opts.check && report.Stale > 0 {
		return fmt.Errorf("%d value(s) still need a previous key; run `databasement reencrypt-secrets` before removing the old key(s)", report.Stale)
	}
	if opts.check {
		fmt.Fprintln(stdout, "Every stored value is encrypted with the current key. The previous key(s) can be removed.")
	} else if report.Reencrypted > 0 {
		fmt.Fprintf(stdout, "Re-encrypted %d value(s) with the current key.\n", report.Reencrypted)
	} else {
		fmt.Fprintln(stdout, "Every stored value is already encrypted with the current key.")
	}
	return nil
}

func printReencryptReport(w io.Writer, report *store.ReencryptReport, check bool) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	thirdHeader := "Re-encrypted"
	if check {
		thirdHeader = "Needs previous key"
	}
	fmt.Fprintf(tw, "Column\tCurrent key\t%s\tUnreadable\n", thirdHeader)
	totalThird := report.Reencrypted
	if check {
		totalThird = report.Stale
	}
	for _, col := range report.Columns {
		third := col.Reencrypted
		if check {
			third = col.Stale
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\n", col.Column, col.Current, third, col.Unreadable)
	}
	fmt.Fprintf(tw, "Total\t%d\t%d\t%d\n", report.Current, totalThird, report.Unreadable)
	_ = tw.Flush()
}
