package podcmd

import (
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/nebari-dev/javo/internal/chatbridge"
)

// NewChatBridge serves chat with pi in a chat app's pod (internal/chatbridge):
// it starts pi in RPC mode for each active conversation and serves the
// gateway's /api/chat routes. Pi is found on PATH, so it runs in the
// environment the command starts in (pod-user.sh activates the app's).
func NewChatBridge() *cobra.Command {
	var listen, dir, sessions, pi string
	var extensions, prompts, skills []string
	var public string
	cmd := &cobra.Command{
		Use:   "chat-bridge",
		Short: "Serve chat with pi over HTTP (the chat app's server)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			if dir == "" {
				dir = home
			}
			// In pi's own folder of the home, which a locked agent may write,
			// whatever folder pi works in.
			if sessions == "" {
				sessions = filepath.Join(home, ".pi", "agent", "chat-sessions")
			}
			if err := os.MkdirAll(chatbridge.PublicSessions(sessions), 0o700); err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			c := chatbridge.Command{Path: pi, Dir: dir, Sessions: sessions, Extensions: extensions, PromptTemplates: prompts, Skills: skills,
				PublicExtension: public, PublicAgentDir: filepath.Join(home, ".pi", "agent", "public")}
			cfg := chatbridge.Config{Start: c.Start, Sessions: sessions, Home: home, Channel: os.Getenv(chatbridge.ChannelEnv)}
			if public != "" {
				cfg.StartPublic, cfg.StartUnnamed = c.Public, c.Unnamed
			}
			return chatbridge.New(cfg).Run(ctx, listen)
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "0.0.0.0:7681", "address to serve on")
	cmd.Flags().StringVar(&dir, "dir", "", "folder pi works in (default: the home folder)")
	cmd.Flags().StringVar(&sessions, "sessions", "", "folder pi keeps the conversations in (default: ~/.pi/agent/chat-sessions)")
	cmd.Flags().StringVar(&pi, "pi", "pi", "the pi command")
	cmd.Flags().StringArrayVar(&extensions, "pi-extension", nil, "a pi extension file pi loads for every conversation (repeatable)")
	cmd.Flags().StringVar(&public, "pi-public-extension", "", "the one pi extension of a conversation whose answer others read (without it there are none)")
	cmd.Flags().StringArrayVar(&prompts, "pi-prompt-template", nil, "a pi prompt template, or a folder of them, pi loads for every conversation (repeatable)")
	cmd.Flags().StringArrayVar(&skills, "pi-skill", nil, "a folder of skills pi loads for every conversation, after the person's own (repeatable)")
	return cmd
}
