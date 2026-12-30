package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
)

// configCmd is drsh config: the configuration a run would take and where it
// comes from, read from the files and the environment alone. It loads for
// itself, as the commands' own load runs the stored "!command" keys, and a
// locked vault must not stop a look at the settings.
func configCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "print the configuration in effect and where it comes from, offline",
		Long: "Prints the configuration a run would take now: the files read, the model, search and run settings,\n" +
			"where each key comes from, and the environment variables that set something. Nothing is asked of\n" +
			"the network, and no key is printed. To check that the services answer: drsh doctor.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			in, err := config.Inspect()
			if err != nil {
				return err
			}
			var out bytes.Buffer
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				enc := json.NewEncoder(&out)
				enc.SetEscapeHTML(false)
				enc.SetIndent("", "  ")
				if err := enc.Encode(configJSON(in)); err != nil {
					return err
				}
			} else {
				writeConfig(&out, in)
			}
			_, err = cmd.OutOrStdout().Write(out.Bytes())
			return err
		},
	}
	cmd.Flags().Bool("json", false, "print it as one JSON object")
	return cmd
}

// configGroups are the headings of the settings' groups.
var configGroups = []struct{ group, title string }{
	{config.GroupSearch, "search and page reading"},
	{config.GroupRun, "run defaults"},
	{config.GroupModels, "phase models"},
	{config.GroupLimits, "limits"},
	{config.GroupApp, "history, export and screen"},
	{config.GroupEffort, "reasoning effort"},
}

// configZero says what a setting's 0 means.
var configZero = map[string]string{
	"sub_topics":           "the planner chooses",
	"sources_per_topic":    "--mode decides",
	"report_words":         "report_format decides",
	"fact_check_max_calls": "up to 8, by what there is to check",
	"report_pages":         "auto",
	"max_tokens":           "no cap",
	"max_cost_usd":         "no cap",
}

type configJSONFile struct {
	Name  string `json:"name"`
	Found bool   `json:"found"`
}

type configJSONModel struct {
	Provider string           `json:"provider"`
	Endpoint string           `json:"endpoint"`
	Model    string           `json:"model"`
	Fallback []string         `json:"fallback,omitempty"`
	Harness  string           `json:"harness,omitempty"`
	Key      config.KeyOrigin `json:"key"`
	// FallbackKeys are the keys of Fallback's entries, in its order.
	FallbackKeys []config.ModelFallbackKey `json:"fallback_keys,omitempty"`
	// PhaseKeys are the phases with a model of their own and its key.
	PhaseKeys []config.PhaseModelKey `json:"phase_keys,omitempty"`
	// Set when endpoint and key are only the fallback to Claude Code's
	// sign-in.
	ClaudeCodeFirst bool `json:"claude_code_first,omitempty"`
}

// configJSON is in as drsh config --json prints it: each group an object of
// config.yaml's own keys.
func configJSON(in config.Inspection) map[string]any {
	files := []configJSONFile{}
	for _, f := range in.Files {
		files = append(files, configJSONFile(f))
	}
	keys := map[string]config.KeyOrigin{}
	for _, k := range in.ServiceKeys {
		keys[k.Name] = k.KeyOrigin
	}
	environment := in.Environment
	if environment == nil {
		environment = []config.EnvironmentSetting{}
	}
	out := map[string]any{
		"config_dir":   in.Dir,
		"files":        files,
		"unread_files": in.Unread,
		"model":        configJSONModel{in.Provider, in.Endpoint, in.Model, in.ModelFallback, in.Harness, in.Key, in.ModelFallbackKeys, in.PhaseModelKeys, in.ClaudeCodeFirst},
		"service_keys": keys,
		"environment":  environment,
	}
	for _, g := range configGroups {
		settings := map[string]any{}
		for _, s := range in.Settings {
			if s.Group == g.group {
				settings[strings.TrimPrefix(s.Key, g.group+".")] = s.Value
			}
		}
		out[g.group] = settings
	}
	return out
}

// writeConfig prints in as text.
func writeConfig(w io.Writer, in config.Inspection) {
	row := func(name, value string) { fmt.Fprintf(w, "  %-20s %s\n", name, printableLine(value)) }
	fmt.Fprintf(w, "config directory: %s\n", printableLine(in.Dir))
	for _, f := range in.Files {
		state := "not there"
		if f.Found {
			state = "found"
		}
		row(f.Name, state)
	}
	for _, f := range in.Unread {
		fmt.Fprintf(w, "! %s holds deep-research settings but is not read: move them to %s\n", printableLine(f), printableLine(in.Dir))
	}

	writeConfigModel(w, row, in)

	for _, g := range configGroups {
		fmt.Fprintf(w, "\n%s\n", g.title)
		for _, s := range in.Settings {
			if s.Group == g.group {
				row(strings.TrimPrefix(s.Key, g.group+"."), settingLine(s.Key, s.Value)+phaseKeyNote(in, s))
			}
		}
		if g.group == config.GroupSearch {
			for _, k := range in.ServiceKeys {
				row(k.Name+" key", keyOriginLine(k.KeyOrigin))
			}
		}
	}

	fmt.Fprintln(w, "\nset by environment variables")
	if len(in.Environment) == 0 {
		fmt.Fprintln(w, "  none")
	}
	for _, e := range in.Environment {
		fmt.Fprintf(w, "  %s\n", printableLine(environmentLine(e)))
	}
}

// phaseKeyNote is where the key of a phase's model comes from, after it.
func phaseKeyNote(in config.Inspection, s config.ResolvedSetting) string {
	for _, k := range in.PhaseModelKeys {
		if s.Group == config.GroupModels && s.Key == config.GroupModels+"."+k.Phase {
			return " (key: " + keyOriginLine(k.KeyOrigin) + ")"
		}
	}
	return ""
}

// writeConfigModel prints in's model, its backups and where their keys come
// from, each line but the heading with row.
func writeConfigModel(w io.Writer, row func(name, value string), in config.Inspection) {
	fmt.Fprintln(w, "\nmodel")
	row("provider", in.Provider)
	fallback := ""
	if in.ClaudeCodeFirst {
		row("first", "Claude Code, when it is signed in")
		fallback = " (fallback)"
	}
	row("endpoint", in.Endpoint+fallback)
	row("model", in.Model)
	if len(in.ModelFallback) > 0 {
		row("fallback", strings.Join(in.ModelFallback, ", "))
	}
	if in.Harness != "" {
		row("harness", in.Harness)
	}
	if in.Key.Source == config.KeyNone {
		fallback = ""
	}
	row("key", keyOriginLine(in.Key)+fallback)
	for _, k := range in.ModelFallbackKeys {
		row("fallback key", k.Fallback+": "+keyOriginLine(k.KeyOrigin))
	}
}

// keyOriginLine is where a key comes from, in words.
func keyOriginLine(k config.KeyOrigin) string {
	switch {
	case k.Command:
		return k.Source + " (command, not run)"
	case k.Variable != "":
		return k.Variable + ", set in " + k.Source
	}
	return k.Source
}

// settingLine is a setting's value in words.
func settingLine(key string, value any) string {
	text := fmt.Sprint(value)
	if list, ok := value.([]string); ok {
		text = strings.Join(list, ", ")
	}
	if text == "" {
		if strings.HasPrefix(key, config.GroupModels+".") {
			if key == config.GroupModels+"."+agent.PhaseRecheck {
				return "off"
			}
			return "main model"
		}
		return "not set"
	}
	if note := configZero[key]; note != "" && text == "0" {
		return "0 (" + note + ")"
	}
	return text
}

// environmentLine is a variable, what it sets and what it replaces.
func environmentLine(e config.EnvironmentSetting) string {
	line := fmt.Sprintf("%s, set in %s: %s", e.Variable, e.Source, e.Setting)
	if e.KeyUsed == nil {
		line += " = " + settingLine(e.Setting, e.Value)
	} else if !*e.KeyUsed {
		line += " (not used)"
	} else if e.Fallback {
		line += " (fallback to Claude Code)"
	}
	switch r := e.Replaces; {
	case r == nil:
	case r.Value == "":
		line += "; replaces another in " + r.File
	default:
		line += "; replaces " + r.Value + " in " + r.File
	}
	return line
}
