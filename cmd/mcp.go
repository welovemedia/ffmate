package cmd

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/welovemedia/ffmate/v2/internal/debug"
	"github.com/welovemedia/ffmate/v2/internal/mcpserver"
	"github.com/yosev/debugo"
)

// mcpHTTPPath is the endpoint the streamable http transport is served on
const mcpHTTPPath = "/mcp"

var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "start an mcp server for a running ffmate instance",
	Long: "Start an mcp server that exposes the REST API of a running ffmate instance as mcp tools.\n" +
		"The mcp server does not process tasks itself, it forwards all tool calls to the instance given by --server.",
}

var mcpStdioCmd = &cobra.Command{
	Use:   "stdio",
	Short: "start the mcp server using the stdio transport",
	Args:  cobra.NoArgs,
	RunE:  mcpStdio,
}

var mcpHTTPCmd = &cobra.Command{
	Use:   "http",
	Short: "start the mcp server using the streamable http transport",
	Long: "Start the mcp server using the streamable http transport (served on " + mcpHTTPPath + ").\n" +
		"Credentials for the ffmate instance are taken from the incoming mcp requests: either basic auth\n" +
		"(Authorization: Basic ...) or an api key (X-API-Key: ... or Authorization: Bearer ...).",
	Args: cobra.NoArgs,
	RunE: mcpHTTP,
}

func init() {
	rootCmd.AddCommand(mcpCmd)
	mcpCmd.AddCommand(mcpStdioCmd)
	mcpCmd.AddCommand(mcpHTTPCmd)

	mcpCmd.PersistentFlags().String("server", "", "url of the ffmate instance (eg. http://localhost:3000)")
	_ = mcpCmd.MarkPersistentFlagRequired("server")

	mcpStdioCmd.Flags().String("basic-auth", "", "credentials of the ffmate instance, either basic auth in form of username:password or an api key")

	mcpHTTPCmd.Flags().String("host", "127.0.0.1", "the host to bind to")
	mcpHTTPCmd.Flags().Uint("port", 3001, "the port to listen to")
	mcpHTTPCmd.Flags().StringSlice("allow-origin", nil, "browser origin allowed to send cross-origin requests, eg. https://app.example.com (repeatable)")
}

func newMCPServer(cmd *cobra.Command, basicAuth string) (*mcp.Server, error) {
	debugo.SetNamespace(viper.GetString("debug"))

	server, _ := cmd.Flags().GetString("server")
	return mcpserver.New(mcpserver.Options{
		Server:    server,
		BasicAuth: basicAuth,
		Version:   viper.GetString("app.version"),
	})
}

func mcpStdio(cmd *cobra.Command, _ []string) error {
	basicAuth, _ := cmd.Flags().GetString("basic-auth")
	server, err := newMCPServer(cmd, basicAuth)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// stdout belongs to the mcp protocol, all logs are written to stderr
	debug.MCP.Info("mcp server running on stdio")
	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func mcpHTTP(cmd *cobra.Command, _ []string) error {
	server, err := newMCPServer(cmd, "")
	if err != nil {
		return err
	}

	host, _ := cmd.Flags().GetString("host")
	port, _ := cmd.Flags().GetUint("port")

	allowedOrigins, _ := cmd.Flags().GetStringSlice("allow-origin")
	handler, err := mcpserver.NewHTTPHandler(server, mcpserver.HTTPOptions{AllowedOrigins: allowedOrigins})
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.Handle(mcpHTTPPath, handler)

	httpServer := &http.Server{
		Addr:              net.JoinHostPort(host, strconv.FormatUint(uint64(port), 10)),
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		debug.MCP.Info("mcp server listening on http://%s%s", httpServer.Addr, mcpHTTPPath)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return httpServer.Shutdown(shutdownCtx)
	}
}
