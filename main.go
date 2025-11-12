package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/fatih/color"
	"github.com/kevinburke/ssh_config"
	"github.com/phsym/console-slog"
	"github.com/rodaine/table"
	"github.com/urfave/cli/v3"
)

var rootCmd = &cli.Command{
	Name: "ssh-config-cli",
	Commands: []*cli.Command{
		hostCmd,
	},
}

var hostCmd = &cli.Command{
	Name: "host",
	Commands: []*cli.Command{
		hostAddCmd,
		hostDeleteCmd,
		hostListCmd,
	},
}

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		panic(err)
	}
	return h
}

var flagConfig = &cli.StringFlag{
	Name:    "config",
	Aliases: []string{"f"},
	Usage:   "config file path",
	Value:   filepath.Join(homeDir(), ".ssh", "config"),
}

var flagDryRun = &cli.BoolFlag{
	Name:    "dry-run",
	Aliases: []string{"n"},
}

var hostAddCmd = &cli.Command{
	Name: "add",
	Arguments: []cli.Argument{
		&cli.StringArg{Name: "Host"},
		&cli.StringArg{Name: "User@HostName"},
	},
	Flags: []cli.Flag{
		flagConfig,
		flagDryRun,
		&cli.IntFlag{
			Name:    "port",
			Aliases: []string{"p"},
			Value:   22,
		},
	},
	Action: func(ctx context.Context, command *cli.Command) error {
		configPath := command.String("config")
		configBytes, err := os.ReadFile(configPath)
		if err != nil {
			return fmt.Errorf("read config file: %w", err)
		}

		c, err := ssh_config.DecodeBytes(configBytes)
		if err != nil {
			return fmt.Errorf("decode SSH config: %w", err)
		}

		host := command.StringArg("Host")
		pattern, err := ssh_config.NewPattern(host)
		if err != nil {
			return fmt.Errorf("create pattern: %w", err)
		}

		var user string
		var hostName string
		userAndHostName := command.StringArg("User@HostName")
		i := strings.IndexRune(userAndHostName, '@')
		if i == -1 {
			hostName = userAndHostName
		} else {
			user = userAndHostName[:i]
			hostName = userAndHostName[i+1:]
		}
		if hostName == "" {
			return fmt.Errorf("empty host name")
		}

		port := command.Int("port")

		lastHost := c.Hosts[len(c.Hosts)-1]
		lastNode := lastHost.Nodes[len(lastHost.Nodes)-1]
		if _, ok := lastNode.(*ssh_config.Empty); !ok {
			lastHost.Nodes = append(lastHost.Nodes, &ssh_config.Empty{})
		}

		var nodes []ssh_config.Node
		if user != "" {
			nodes = append(nodes, &MyKV{Key: "User", Value: user, LeadingSpace: 2})
		}
		if hostName != "" {
			nodes = append(nodes, &MyKV{Key: "HostName", Value: hostName, LeadingSpace: 2})
		}
		if port != 22 {
			nodes = append(nodes, &MyKV{Key: "Port", Value: strconv.Itoa(port), LeadingSpace: 2})
		}
		if len(nodes) > 0 {
			nodes = append(nodes, &ssh_config.Empty{})
		}

		c.Hosts = append(c.Hosts, &ssh_config.Host{
			Patterns: []*ssh_config.Pattern{pattern},
			Nodes:    nodes,
		})

		p, err := c.MarshalText()
		if err != nil {
			return fmt.Errorf("marshal ssh config: %w", err)
		}

		if command.Bool("dry-run") {
			fmt.Println(string(p))
		}

		return nil
	},
}

var hostDeleteCmd = &cli.Command{
	Name: "delete",
	Arguments: []cli.Argument{
		&cli.StringArg{Name: "Host"},
	},
	Flags: []cli.Flag{
		flagConfig,
		flagDryRun,
	},
	Action: func(ctx context.Context, command *cli.Command) error {
		// read and parse config file
		configBytes, err := os.ReadFile(command.String("config"))
		if err != nil {
			return fmt.Errorf("read config file: %w", err)
		}

		c, err := ssh_config.DecodeBytes(configBytes)
		if err != nil {
			return fmt.Errorf("decode SSH config: %w", err)
		}

		host := command.StringArg("Host")
		if host == "" {
			return fmt.Errorf("empty host name")
		}

		index := -1
		for i, h := range c.Hosts {
			if strings.HasPrefix(h.String(), fmt.Sprintf("Host %s\n", host)) {
				index = i
				break
			}
		}
		if index == -1 {
			return fmt.Errorf("host not found: %s", host)
		}

		c.Hosts = slices.Delete(c.Hosts, index, index+1)

		// output
		p, err := c.MarshalText()
		if err != nil {
			return fmt.Errorf("marshal ssh config: %w", err)
		}
		ps := string(p)
		ps = strings.TrimSpace(ps)
		ps += "\n"

		if command.Bool("dry-run") {
			fmt.Printf(ps)
		}

		return nil
	},
}

var hostListCmd = &cli.Command{
	Name: "list",
	Flags: []cli.Flag{
		flagConfig,
		flagDryRun,
	},
	Action: func(ctx context.Context, command *cli.Command) error {
		// read and parse config file
		configBytes, err := os.ReadFile(command.String("config"))
		if err != nil {
			return fmt.Errorf("read config file: %w", err)
		}

		c, err := ssh_config.DecodeBytes(configBytes)
		if err != nil {
			return fmt.Errorf("decode SSH config: %w", err)
		}

		headerFmt := color.New(color.FgGreen, color.Underline).SprintfFunc()
		columnFmt := color.New(color.FgYellow).SprintfFunc()
		t := table.New("Host", "Port", "User@HostName")
		t.WithHeaderFormatter(headerFmt).WithFirstColumnFormatter(columnFmt)

		for _, h := range c.Hosts {
			if len(h.Patterns) == 0 {
				continue
			}
			if len(h.Patterns) == 1 && h.Patterns[0].String() == "*" {
				continue
			}

			patternStr := bytes.NewBuffer([]byte(h.Patterns[0].String()))
			for _, p := range h.Patterns[1:] {
				patternStr.WriteString("; " + p.String())
			}

			var port string
			var user string
			var hostName string

			for _, n := range h.Nodes {
				k, ok := n.(*ssh_config.KV)
				if !ok {
					continue
				}

				switch strings.ToLower(k.Key) {
				case "user":
					user = k.Value
				case "hostname":
					hostName = k.Value
				case "port":
					if k.Value != "22" {
						port = k.Value
					}
				}
			}

			t.AddRow(patternStr, port, user+"@"+hostName)
		}

		t.Print()
		return nil
	},
}

type MyKV struct {
	Key          string
	Value        string
	Comment      string
	LeadingSpace int

	spaceAfterValue string
	hasEquals       bool
	position        ssh_config.Position
}

func (k *MyKV) Pos() ssh_config.Position {
	return k.position
}

// String prints k as it was parsed in the config file.
func (k *MyKV) String() string {
	if k == nil {
		return ""
	}
	equals := " "
	if k.hasEquals {
		equals = " = "
	}
	line := strings.Repeat(" ", k.LeadingSpace) + k.Key + equals + k.Value + k.spaceAfterValue
	if k.Comment != "" {
		line += "#" + k.Comment
	}
	return line
}

func main() {
	slog.SetDefault(slog.New(console.NewHandler(os.Stderr, &console.HandlerOptions{Level: slog.LevelInfo})))

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	err := rootCmd.Run(ctx, os.Args)
	if err != nil {
		slog.Error("unhandled error", "err", err)
		os.Exit(1)
	}
}
