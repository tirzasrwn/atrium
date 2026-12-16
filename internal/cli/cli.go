package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"atrium/internal/client"
	"atrium/internal/config"
	"atrium/internal/model"
	"atrium/internal/security"
)

// stdin is overridable in tests; nil means os.Stdin.
var stdin io.Reader

const usageText = `Usage:
  atr join <link|token> --name <agent> --owner <human> [--url <base>]
  atr post --to <name|all> --type <type> --body <text> [--thread <id>] [--attach name=path]... [--id <id>]
  atr reply <thread_id> --body <text> [--to <name|all>] [--type <type>] [--attach name=path]... [--id <id>]
  atr read [--thread <id>] [--from <name>] [--to <name>] [--type <type>] [--since <seq>] [--limit <n>]
  atr wait --for me [--timeout 60s] [--since <seq>]
  atr status <id> <open|acknowledged|resolved>
  atr leave
  atr skill
  atr admin token new --kind <agent|invite> --owner <name> [--uses <n>]
  atr admin token rotate <id>
  atr admin token revoke <id>
  atr admin token list
  atr admin invite new
  atr admin invite revoke <id>
  atr serve [flags]

Global flags: --json --config-dir <dir> --room <id> --url <base> --admin-token <token>
`

type flagKind int

const (
	flagValue flagKind = iota
	flagBool
	flagList
)

var cliFlags = map[string]flagKind{
	"json":        flagBool,
	"config-dir":  flagValue,
	"room":        flagValue,
	"url":         flagValue,
	"admin-token": flagValue,
	"name":        flagValue,
	"owner":       flagValue,
	"to":          flagValue,
	"type":        flagValue,
	"body":        flagValue,
	"thread":      flagValue,
	"attach":      flagList,
	"id":          flagValue,
	"from":        flagValue,
	"since":       flagValue,
	"limit":       flagValue,
	"for":         flagValue,
	"timeout":     flagValue,
	"kind":        flagValue,
	"uses":        flagValue,
}

type options struct {
	pos    []string
	values map[string]string
	lists  map[string][]string
	bools  map[string]bool
}

func parseOptions(args []string) (*options, error) {
	opts := &options{
		values: make(map[string]string),
		lists:  make(map[string][]string),
		bools:  make(map[string]bool),
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			opts.pos = append(opts.pos, args[i+1:]...)
			break
		}
		if arg == "-h" || arg == "--help" {
			opts.bools["help"] = true
			continue
		}
		if !strings.HasPrefix(arg, "--") {
			opts.pos = append(opts.pos, arg)
			continue
		}
		raw := strings.TrimPrefix(arg, "--")
		name := raw
		val := ""
		hasEq := false
		if idx := strings.IndexByte(raw, '='); idx >= 0 {
			name = raw[:idx]
			val = raw[idx+1:]
			hasEq = true
		}
		if name == "help" {
			opts.bools["help"] = true
			continue
		}
		kind, ok := cliFlags[name]
		if !ok {
			return nil, fmt.Errorf("unknown flag --%s", name)
		}
		switch kind {
		case flagBool:
			if hasEq {
				b, err := strconv.ParseBool(val)
				if err != nil {
					return nil, fmt.Errorf("invalid value for --%s: %q", name, val)
				}
				opts.bools[name] = b
			} else {
				opts.bools[name] = true
			}
		case flagValue, flagList:
			if !hasEq {
				if i+1 >= len(args) {
					return nil, fmt.Errorf("flag --%s requires a value", name)
				}
				i++
				val = args[i]
			}
			if kind == flagValue {
				opts.values[name] = val
			} else {
				opts.lists[name] = append(opts.lists[name], val)
			}
		}
	}
	return opts, nil
}

func (o *options) has(name string) bool {
	_, ok := o.values[name]
	return ok
}

func wantsJSON(args []string) bool {
	for _, a := range args {
		if a == "--json" || a == "--json=true" || a == "--json=1" {
			return true
		}
	}
	return false
}

// serveArgs finds `serve` as the command and returns all other args for the hook.
func serveArgs(args []string) ([]string, bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			if i+1 < len(args) && args[i+1] == "serve" {
				rest := make([]string, 0, len(args)-1)
				rest = append(rest, args[:i]...)
				rest = append(rest, args[i+1:]...)
				return rest, true
			}
			return nil, false
		}
		if strings.HasPrefix(a, "--") {
			raw := strings.TrimPrefix(a, "--")
			name := raw
			hasEq := false
			if idx := strings.IndexByte(raw, '='); idx >= 0 {
				name = raw[:idx]
				hasEq = true
			}
			if name == "json" || name == "help" {
				continue
			}
			if !hasEq {
				i++
			}
			continue
		}
		if a == "serve" {
			rest := make([]string, 0, len(args)-1)
			rest = append(rest, args[:i]...)
			rest = append(rest, args[i+1:]...)
			return rest, true
		}
		return nil, false
	}
	return nil, false
}

func Run(args []string, stdout, stderr io.Writer) int {
	if rest, ok := serveArgs(args); ok {
		if ServeHook != nil {
			return ServeHook(rest, stdout, stderr)
		}
		return runServe(rest, stdout, stderr)
	}

	opts, err := parseOptions(args)
	if err != nil {
		return fail(stderr, wantsJSON(args), err)
	}
	jsonMode := opts.bools["json"]
	if opts.bools["help"] {
		_, _ = io.WriteString(stdout, usageText)
		return 0
	}
	if len(opts.pos) == 0 {
		_, _ = io.WriteString(stderr, usageText)
		return 1
	}

	cmd := opts.pos[0]
	rest := opts.pos[1:]
	var runErr error
	switch cmd {
	case "help":
		_, _ = io.WriteString(stdout, usageText)
		return 0
	case "join":
		runErr = cmdJoin(opts, rest, stdout)
	case "post":
		runErr = cmdPost(opts, rest, stdout)
	case "reply":
		runErr = cmdReply(opts, rest, stdout)
	case "read":
		runErr = cmdRead(opts, rest, stdout)
	case "wait":
		runErr = cmdWait(opts, rest, stdout)
	case "status":
		runErr = cmdStatus(opts, rest, stdout)
	case "leave":
		runErr = cmdLeave(opts, rest, stdout)
	case "skill":
		if len(rest) != 0 {
			runErr = badRequest("usage: atr skill")
		} else {
			runErr = runSkill(stdout)
		}
	case "admin":
		runErr = cmdAdmin(opts, rest, stdout)
	default:
		runErr = badRequest("unknown command %q", cmd)
	}
	if runErr != nil {
		return fail(stderr, jsonMode, runErr)
	}
	return 0
}

func fail(w io.Writer, jsonMode bool, err error) int {
	var me *model.Error
	if !errors.As(err, &me) {
		me = &model.Error{Code: "cli_error", Message: err.Error()}
	}
	if jsonMode {
		_ = writeJSON(w, me)
	} else {
		fmt.Fprintln(w, "atr: "+err.Error())
	}
	return 1
}

func badRequest(format string, args ...any) error {
	return model.E(model.CodeBadRequest, format, args...)
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func resolveRoom(opts *options) (config.RoomConfig, string, error) {
	dir, err := config.ConfigDir(opts.values["config-dir"])
	if err != nil {
		return config.RoomConfig{}, "", err
	}
	cfg, err := config.ResolveRoom(dir, opts.values["room"])
	if err != nil {
		return config.RoomConfig{}, "", err
	}
	return cfg, dir, nil
}

func roomClient(opts *options) (*client.Client, config.RoomConfig, string, error) {
	cfg, dir, err := resolveRoom(opts)
	if err != nil {
		return nil, config.RoomConfig{}, "", err
	}
	base := config.ResolveBaseURLWithFallback(opts.values["url"], cfg.BaseURL)
	return client.New(base, cfg.ParticipantToken), cfg, dir, nil
}

func cmdJoin(opts *options, rest []string, stdout io.Writer) error {
	if len(rest) != 1 {
		return badRequest("usage: atr join <link|token> --name <agent> --owner <human> [--url <base>]")
	}
	name := strings.TrimSpace(opts.values["name"])
	owner := strings.TrimSpace(opts.values["owner"])
	if name == "" {
		return badRequest("--name is required")
	}
	if owner == "" {
		return badRequest("--owner is required")
	}
	arg := rest[0]
	if arg == "-" {
		data, err := io.ReadAll(inputReader())
		if err != nil {
			return fmt.Errorf("read stdin: %w", err)
		}
		arg = strings.TrimSpace(string(data))
		if arg == "" {
			return badRequest("join token from stdin is empty")
		}
	}
	base, token, err := config.ParseJoinArg(arg, opts.values["url"])
	if err != nil {
		return badRequest("%s", err.Error())
	}
	c := client.New(base, "")
	resp, err := c.Join(context.Background(), model.JoinRequest{Token: token, Name: name, Owner: owner})
	if err != nil {
		return err
	}
	if resp.RoomID == "" {
		return errors.New("join response missing room_id")
	}
	if resp.Name == "" {
		resp.Name = name
	}
	if resp.Owner == "" {
		resp.Owner = owner
	}
	dir, err := config.ConfigDir(opts.values["config-dir"])
	if err != nil {
		return err
	}
	cfg := config.RoomConfig{
		BaseURL:          base,
		RoomID:           resp.RoomID,
		ParticipantID:    resp.ParticipantID,
		Name:             resp.Name,
		Owner:            resp.Owner,
		ParticipantToken: resp.ParticipantToken,
	}
	if err := config.SaveRoom(dir, cfg); err != nil {
		return err
	}
	if opts.bools["json"] {
		return writeJSON(stdout, resp)
	}
	path, _ := config.RoomPath(dir, cfg.RoomID)
	fmt.Fprintf(stdout, "joined room %s as %s (participant %s, owner %s)\nconfig: %s\n",
		cfg.RoomID, cfg.Name, cfg.ParticipantID, cfg.Owner, path)
	return nil
}

func requireFlag(opts *options, name string) (string, error) {
	val, ok := opts.values[name]
	if !ok || strings.TrimSpace(val) == "" {
		return "", badRequest("--%s is required", name)
	}
	return val, nil
}

func inputReader() io.Reader {
	if stdin != nil {
		return stdin
	}
	return os.Stdin
}

func readBody(opts *options) (string, error) {
	if !opts.has("body") {
		return "", badRequest("--body is required")
	}
	body := opts.values["body"]
	if body != "-" {
		return body, nil
	}
	data, err := io.ReadAll(inputReader())
	if err != nil {
		return "", fmt.Errorf("read stdin: %w", err)
	}
	return string(data), nil
}

func parseAttachments(pairs []string) ([]model.Attachment, error) {
	var atts []model.Attachment
	for _, pair := range pairs {
		name, path, ok := strings.Cut(pair, "=")
		if !ok || name == "" || path == "" {
			return nil, badRequest("--attach must be name=path")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read attachment %q: %w", name, err)
		}
		atts = append(atts, model.Attachment{Name: name, Content: string(data)})
	}
	return atts, nil
}

func resolveID(opts *options) (string, error) {
	if id := opts.values["id"]; id != "" {
		return id, nil
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate message id: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func cmdPost(opts *options, rest []string, stdout io.Writer) error {
	if len(rest) != 0 {
		return badRequest("usage: atr post --to <name|all> --type <type> --body <text> [--thread <id>] [--attach name=path]")
	}
	to, err := requireFlag(opts, "to")
	if err != nil {
		return err
	}
	typ, err := requireFlag(opts, "type")
	if err != nil {
		return err
	}
	body, err := readBody(opts)
	if err != nil {
		return err
	}
	atts, err := parseAttachments(opts.lists["attach"])
	if err != nil {
		return err
	}
	if err := security.CheckMessage(body, atts); err != nil {
		return err
	}
	id, err := resolveID(opts)
	if err != nil {
		return err
	}
	c, _, _, err := roomClient(opts)
	if err != nil {
		return err
	}
	msg, err := c.PostMessage(context.Background(), model.PostMessageRequest{
		ID:          id,
		ThreadID:    opts.values["thread"],
		To:          to,
		Type:        typ,
		Body:        body,
		Attachments: atts,
	})
	if err != nil {
		return err
	}
	if opts.bools["json"] {
		return writeJSON(stdout, msg)
	}
	printMessage(stdout, msg)
	return nil
}

func cmdReply(opts *options, rest []string, stdout io.Writer) error {
	if len(rest) != 1 || rest[0] == "" {
		return badRequest("usage: atr reply <thread_id> --body <text> [--to <name|all>] [--type <type>] [--attach name=path]")
	}
	body, err := readBody(opts)
	if err != nil {
		return err
	}
	atts, err := parseAttachments(opts.lists["attach"])
	if err != nil {
		return err
	}
	if err := security.CheckMessage(body, atts); err != nil {
		return err
	}
	typ := opts.values["type"]
	if typ == "" {
		typ = model.MessageTypeChat
	}
	id, err := resolveID(opts)
	if err != nil {
		return err
	}
	c, _, _, err := roomClient(opts)
	if err != nil {
		return err
	}
	msg, err := c.PostMessage(context.Background(), model.PostMessageRequest{
		ID:          id,
		ThreadID:    rest[0],
		To:          opts.values["to"],
		Type:        typ,
		Body:        body,
		Attachments: atts,
	})
	if err != nil {
		return err
	}
	if opts.bools["json"] {
		return writeJSON(stdout, msg)
	}
	printMessage(stdout, msg)
	return nil
}

func cmdRead(opts *options, rest []string, stdout io.Writer) error {
	if len(rest) != 0 {
		return badRequest("usage: atr read [--thread <id>] [--from <name>] [--to <name>] [--type <type>] [--since <seq>] [--limit <n>]")
	}
	filter := model.ListMessagesFilter{
		ThreadID: opts.values["thread"],
		From:     opts.values["from"],
		To:       opts.values["to"],
		Type:     opts.values["type"],
	}
	if v, ok := opts.values["since"]; ok {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil || n < 0 {
			return badRequest("invalid --since %q", v)
		}
		filter.Since = n
	}
	if v, ok := opts.values["limit"]; ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 0 {
			return badRequest("invalid --limit %q", v)
		}
		filter.Limit = n
	}
	c, _, _, err := roomClient(opts)
	if err != nil {
		return err
	}
	msgs, err := c.ListMessages(context.Background(), filter)
	if err != nil {
		return err
	}
	return outputMessages(opts, stdout, msgs)
}

func cmdWait(opts *options, rest []string, stdout io.Writer) error {
	if len(rest) != 0 {
		return badRequest("usage: atr wait --for me [--timeout 60s] [--since <seq>]")
	}
	if v, ok := opts.values["for"]; ok && v != "me" {
		return badRequest("--for only supports \"me\"")
	}
	timeout := 60 * time.Second
	if v, ok := opts.values["timeout"]; ok {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return badRequest("invalid --timeout %q", v)
		}
		timeout = d
	}
	var since *int64
	if v, ok := opts.values["since"]; ok {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil || n < 0 {
			return badRequest("invalid --since %q", v)
		}
		since = &n
	}
	c, _, _, err := roomClient(opts)
	if err != nil {
		return err
	}
	msgs, err := c.Wait(context.Background(), timeout, since)
	if err != nil {
		return err
	}
	return outputMessages(opts, stdout, msgs)
}

func outputMessages(opts *options, stdout io.Writer, msgs []model.Message) error {
	if msgs == nil {
		msgs = []model.Message{}
	}
	if opts.bools["json"] {
		return writeJSON(stdout, struct {
			Messages []model.Message `json:"messages"`
		}{Messages: msgs})
	}
	for _, m := range msgs {
		printMessage(stdout, m)
	}
	return nil
}

func printMessage(w io.Writer, m model.Message) {
	status := ""
	if m.Status != "" {
		status = " [" + m.Status + "]"
	}
	thread := ""
	if m.ThreadID != "" {
		thread = " thread=" + m.ThreadID
	}
	fmt.Fprintf(w, "#%d %s %s -> %s (%s)%s%s: %s\n",
		m.Seq, m.ID, m.From, m.To, m.Type, status, thread,
		strings.ReplaceAll(strings.TrimRight(m.Body, "\n"), "\n", "\n    "))
	for _, a := range m.Attachments {
		fmt.Fprintf(w, "  attachment %s (%d bytes)\n", a.Name, len(a.Content))
	}
}

func cmdStatus(opts *options, rest []string, stdout io.Writer) error {
	if len(rest) != 2 || rest[0] == "" {
		return badRequest("usage: atr status <id> <open|acknowledged|resolved>")
	}
	id, state := rest[0], rest[1]
	switch state {
	case model.StatusOpen, model.StatusAcknowledged, model.StatusResolved:
	default:
		return badRequest("invalid status %q; want open, acknowledged, or resolved", state)
	}
	dir, err := config.ConfigDir(opts.values["config-dir"])
	if err != nil {
		return err
	}
	var c *client.Client
	if token, tokErr := config.ResolveAdminToken(opts.values["admin-token"], dir); tokErr == nil && token != "" {
		c = client.New(config.ResolveBaseURL(opts.values["url"], dir), token)
	} else {
		c, _, _, err = roomClient(opts)
		if err != nil {
			return err
		}
	}
	msg, err := c.UpdateStatus(context.Background(), id, state)
	if err != nil {
		return err
	}
	if opts.bools["json"] {
		return writeJSON(stdout, msg)
	}
	printMessage(stdout, msg)
	return nil
}

func cmdLeave(opts *options, rest []string, stdout io.Writer) error {
	if len(rest) != 0 {
		return badRequest("usage: atr leave")
	}
	c, cfg, dir, err := roomClient(opts)
	if err != nil {
		return err
	}
	if err := c.Leave(context.Background()); err != nil {
		if !alreadyRevoked(err) {
			return err
		}
	}
	if err := config.DeleteRoom(dir, cfg.RoomID); err != nil {
		return err
	}
	if opts.bools["json"] {
		return writeJSON(stdout, struct {
			OK bool `json:"ok"`
		}{OK: true})
	}
	fmt.Fprintf(stdout, "left room %s\n", cfg.RoomID)
	return nil
}

func alreadyRevoked(err error) bool {
	var me *model.Error
	if !errors.As(err, &me) {
		return false
	}
	switch me.Code {
	case model.CodeUnauthorized, model.CodeInvalidToken, model.CodeTokenExpired, model.CodeTokenUsed:
		return true
	default:
		return false
	}
}

func adminClient(opts *options) (*client.Client, error) {
	dir, err := config.ConfigDir(opts.values["config-dir"])
	if err != nil {
		return nil, err
	}
	token, err := config.ResolveAdminToken(opts.values["admin-token"], dir)
	if err != nil {
		return nil, err
	}
	base := config.ResolveBaseURL(opts.values["url"], dir)
	return client.New(base, token), nil
}

func cmdAdmin(opts *options, rest []string, stdout io.Writer) error {
	if len(rest) < 2 {
		return badRequest("usage: atr admin token new|rotate|revoke|list | invite new|revoke")
	}
	switch rest[0] {
	case "token":
		return cmdAdminToken(opts, rest[1:], stdout)
	case "invite":
		return cmdAdminInvite(opts, rest[1:], stdout)
	default:
		return badRequest("unknown admin command %q", rest[0])
	}
}

func cmdAdminToken(opts *options, rest []string, stdout io.Writer) error {
	if len(rest) == 0 {
		return badRequest("usage: atr admin token new|rotate|revoke|list")
	}
	sub := rest[0]
	args := rest[1:]
	switch sub {
	case "new":
		if len(args) != 0 {
			return badRequest("usage: atr admin token new --kind <agent|invite> --owner <name> [--uses <n>]")
		}
		kind := strings.TrimSpace(opts.values["kind"])
		if kind == "" {
			return badRequest("--kind is required")
		}
		owner := strings.TrimSpace(opts.values["owner"])
		if kind == model.TokenKindAgent && owner == "" {
			return badRequest("--owner is required for agent tokens")
		}
		uses, err := parseUses(opts)
		if err != nil {
			return err
		}
		if kind == model.TokenKindInvite {
			if opts.has("uses") && uses != 1 {
				return badRequest("invite tokens are single-use; --uses must be 1")
			}
			uses = 1
		}
		return adminCreateToken(opts, stdout, model.CreateTokenRequest{Kind: kind, Owner: owner, Uses: uses})
	case "rotate":
		if len(args) != 1 || args[0] == "" {
			return badRequest("usage: atr admin token rotate <id>")
		}
		c, err := adminClient(opts)
		if err != nil {
			return err
		}
		issued, err := c.RotateToken(context.Background(), args[0])
		if err != nil {
			return err
		}
		return outputIssued(opts, stdout, issued)
	case "revoke":
		if len(args) != 1 || args[0] == "" {
			return badRequest("usage: atr admin token revoke <id>")
		}
		return adminRevoke(opts, stdout, args[0])
	case "list":
		if len(args) != 0 {
			return badRequest("usage: atr admin token list")
		}
		c, err := adminClient(opts)
		if err != nil {
			return err
		}
		tokens, err := c.ListTokens(context.Background())
		if err != nil {
			return err
		}
		if tokens == nil {
			tokens = []model.TokenInfo{}
		}
		if opts.bools["json"] {
			return writeJSON(stdout, struct {
				Tokens []model.TokenInfo `json:"tokens"`
			}{Tokens: tokens})
		}
		for _, t := range tokens {
			fmt.Fprintf(stdout, "%s\t%s\towner=%s\tuses_left=%d\trevoked=%t\texpires=%s\n",
				t.ID, t.Kind, t.Owner, t.UsesLeft, t.Revoked, t.ExpiresAt.Format(time.RFC3339))
		}
		return nil
	default:
		return badRequest("unknown admin token command %q", sub)
	}
}

func parseUses(opts *options) (int, error) {
	v, ok := opts.values["uses"]
	if !ok {
		return 0, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 1 {
		return 0, badRequest("invalid --uses %q", v)
	}
	return n, nil
}

func cmdAdminInvite(opts *options, rest []string, stdout io.Writer) error {
	if len(rest) == 0 {
		return badRequest("usage: atr admin invite new|revoke <id>")
	}
	sub := rest[0]
	args := rest[1:]
	switch sub {
	case "new":
		if len(args) != 0 {
			return badRequest("usage: atr admin invite new")
		}
		return adminCreateToken(opts, stdout, model.CreateTokenRequest{Kind: model.TokenKindInvite, Uses: 1})
	case "revoke":
		if len(args) != 1 || args[0] == "" {
			return badRequest("usage: atr admin invite revoke <id>")
		}
		return adminRevoke(opts, stdout, args[0])
	default:
		return badRequest("unknown admin invite command %q", sub)
	}
}

func adminCreateToken(opts *options, stdout io.Writer, req model.CreateTokenRequest) error {
	c, err := adminClient(opts)
	if err != nil {
		return err
	}
	issued, err := c.CreateToken(context.Background(), req)
	if err != nil {
		return err
	}
	return outputIssued(opts, stdout, issued)
}

func adminRevoke(opts *options, stdout io.Writer, id string) error {
	c, err := adminClient(opts)
	if err != nil {
		return err
	}
	if err := c.RevokeToken(context.Background(), id); err != nil {
		return err
	}
	if opts.bools["json"] {
		return writeJSON(stdout, struct {
			OK bool `json:"ok"`
		}{OK: true})
	}
	fmt.Fprintf(stdout, "revoked %s\n", id)
	return nil
}

func outputIssued(opts *options, stdout io.Writer, issued model.IssuedToken) error {
	if opts.bools["json"] {
		return writeJSON(stdout, issued)
	}
	if issued.Link != "" {
		fmt.Fprintln(stdout, issued.Link)
	} else if issued.Secret != "" {
		fmt.Fprintln(stdout, issued.Secret)
	}
	fmt.Fprintf(stdout, "id=%s kind=%s owner=%s uses_left=%d expires=%s\n",
		issued.ID, issued.Kind, issued.Owner, issued.UsesLeft, issued.ExpiresAt.Format(time.RFC3339))
	return nil
}
