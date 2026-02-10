package main

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

func newURLsCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "urls",
		Short: "Print Boltbot gateway/dashboard URLs",
		Run: func(cmd *cobra.Command, args []string) {
			hostPort := firstHostPort(a.cfg.Docker.Ports)
			if hostPort == "" {
				hostPort = "127.0.0.1:18789"
			} else if !strings.Contains(hostPort, ":") {
				hostPort = "127.0.0.1:" + hostPort
			}

			gateway := "http://" + hostPort
			dashboard := gateway + "/"
			fmt.Fprintln(cmd.OutOrStdout(), "gateway:", gateway)
			fmt.Fprintln(cmd.OutOrStdout(), "dashboard:", dashboard)
		},
	}
}

func firstHostPort(ports []string) string {
	// Expect host:container, like "18789:18789" or "127.0.0.1:18789:18789".
	for _, p := range ports {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		parts := strings.Split(p, ":")
		if len(parts) == 2 {
			// hostPort:containerPort
			return net.JoinHostPort("127.0.0.1", parts[0])
		}
		if len(parts) == 3 {
			// hostIP:hostPort:containerPort
			return net.JoinHostPort(parts[0], parts[1])
		}
	}
	// If ports look like "18789" (rare), accept it.
	for _, p := range ports {
		p = strings.TrimSpace(p)
		if _, err := strconv.Atoi(p); err == nil {
			return p
		}
	}
	return ""
}
