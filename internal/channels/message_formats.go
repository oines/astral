package channels

import (
	"context"
	"fmt"
	"slices"
	"strings"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/harness"
)

// MessageTool describes only the selected account's implemented presentation
// capabilities. Resolving it never contacts the platform or exposes credentials.
func (s *Service) MessageTool(ctx context.Context, agentID, conversationID string) (core.ToolDefinition, error) {
	var chat domain.Conversation
	if err := s.Store.Get(ctx, "conversations", conversationID, &chat); err != nil {
		return core.ToolDefinition{}, err
	}
	var account domain.Connection
	if err := s.Store.Get(ctx, "connections", chat.ConnectionID, &account); err != nil {
		return core.ToolDefinition{}, err
	}
	if account.AgentID != agentID {
		return core.ToolDefinition{}, domain.Forbidden("chat belongs to another Bot")
	}
	// As with Capabilities, built-ins have static schemas. Only a NapCat
	// group needs a different declaration from a private chat.
	if def, ok := builtInMessageTools[account.Adapter]; ok && s.Registry[account.Adapter] != nil {
		if account.Adapter == "qq.napcat" && chat.Kind == "group" {
			def = napcatGroupMessageTool
		}
		def.Parameters = slices.Clone(def.Parameters)
		return def, nil
	}
	a, err := s.adapter(ctx, account)
	if err != nil {
		return core.ToolDefinition{}, err
	}
	return messageTool(a.Capabilities(), chat.Kind), nil
}

var builtInMessageTools = func() map[string]core.ToolDefinition {
	tools := make(map[string]core.ToolDefinition, len(builtInAdapters))
	for name, adapter := range builtInAdapters {
		tools[name] = messageTool(adapter.capabilities(), "private")
	}
	return tools
}()

var napcatGroupMessageTool = messageTool((&napcat{}).Capabilities(), "group")

func messageTool(c Capabilities, chatKind string) core.ToolDefinition {
	description := "Send a message to the bound chat. Use text with optional attachments, or use parts for ordered content. The destination is set automatically."
	parts := "Ordered content. Omit top-level text and attachments. Include spaces and line breaks explicitly."
	if c.FileSending {
		parts += " For each image or file, supply either path on the selected Computer or an astral-file:// file_uri."
	}
	attachments := "Computer paths or astral-file:// references. Put files here to send them. Pasting an internal file link into text only produces a placeholder."
	format := "Choose the message body's format."
	reply := "Use a message ID from the current chat."
	mentions := false
	switch c.Adapter {
	case "telegram.bot":
		mentions = true
		format = "Choose markdown or html for Telegram Rich Messages with headings, tables, lists, quotes, links and code blocks. Use Rich Markdown syntax, not MarkdownV2 escaping."
		parts += " Mix text, mentions, images and documents in one Rich Message. Set user_id to the numeric Telegram user ID as a string. name is an optional display label. Use up to 50 media items per Rich Message."
		attachments += " PNG, JPEG and WebP attachments normally appear as photos. Use as_document=true for original files or a file part for a specific document."
	case "feishu.bot":
		mentions = true
		format = "Use markdown for a rich post with tables, task lists or fenced code blocks. Use # for headings. Avoid raw HTML."
		parts += " Mix text, mentions and images in a post. For mention.user_id, use the person's open_id for this app (ou_…). name is optional. Each image occupies its own paragraph. Images may be up to 10 MiB each. A file part is sent separately."
		attachments += " Attachments are sent as separate files, including images. To display a picture inside a post, use an image part."
	case "weixin.ilink":
		description += " Private chats only. The user must have messaged the Bot first. Native mentions and quoted replies are unavailable."
		format = "Use markdown for bold, links, lists, quotes, tables, code and headings 1–4. CJK italics and headings 5–6 lose their styling. Markdown images become text only."
		attachments += " Use attachments for automatic photo or video delivery."
		parts += " For an image between two text sections, use an image part. A file part sends a document. Text and media are sent as separate messages in order."
	case "qq.bot":
		format = "Use markdown for native QQ Markdown or markdown_template for an approved template. Both require the corresponding account permissions. A rejection returns an error without automatic fallback to plain text."
		reply = "Use the incoming message ID as QQ reply context. If omitted, Astral tries the latest inbound message in this chat. A visible quote is not guaranteed."
		attachments += " Use attachments to detect images, audio and video automatically."
		parts += " An explicit file part sends a document. Text and media are sent separately in order. Native mention parts are unavailable."
	case "qq.napcat":
		description += " Text is literal. Markdown and CQ codes appear as typed."
		if chatKind == "group" {
			mentions = true
			parts += " In groups, use a mention part with the numeric QQ number as a string in user_id. Include any spaces around the mention in the adjacent text."
		}
		reply = "Use an archived message ID from this chat that NapCat can still verify."
		parts += " Use an image part to display a picture or a file part to send a document. Each outgoing message carries at most one media item. Astral splits multiple media items in order."
	}

	partTypes := []string{"text"}
	fields := map[string]any{"text": map[string]any{"type": "string"}}
	if mentions {
		partTypes = append(partTypes, "mention")
		fields["user_id"] = map[string]any{"type": "string"}
		fields["name"] = map[string]any{"type": "string"}
	}
	if c.FileSending {
		partTypes = append(partTypes, "image", "file")
		fields["path"] = map[string]any{"type": "string"}
		fields["file_uri"] = map[string]any{"type": "string"}
	}
	fields["type"] = map[string]any{"type": "string", "enum": partTypes}
	properties := map[string]any{
		"text": map[string]any{"type": "string", "description": "Message body. Plain text by default."},
		"parts": map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "description": parts,
			"items": map[string]any{"type": "object", "additionalProperties": false, "properties": fields, "required": []string{"type"}}},
	}
	if c.ReplyReferences {
		properties["reply_to"] = map[string]any{"type": "string", "description": reply}
	}
	if c.FileSending {
		properties["attachments"] = map[string]any{"type": "array", "items": map[string]any{"type": "string", "minLength": 1}, "description": attachments}
	}
	if len(c.MessageFormats) > 1 {
		properties["format"] = map[string]any{"type": "string", "enum": c.MessageFormats, "description": format}
	}
	for _, name := range c.MessageParameters {
		switch name {
		case "title":
			properties[name] = map[string]any{"type": "string", "description": "Optional post title. Requires format=markdown."}
		case "disable_notification":
			properties[name] = map[string]any{"type": "boolean", "description": "Send silently."}
		case "as_document":
			properties[name] = map[string]any{"type": "boolean", "description": "Send images as original files."}
		case "markdown_template":
			properties[name] = map[string]any{"type": "object", "additionalProperties": false,
				"properties": map[string]any{
					"custom_template_id": map[string]any{"type": "string", "minLength": 1},
					"params": map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": false,
						"properties": map[string]any{"key": map[string]any{"type": "string", "minLength": 1}, "values": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "string"}}}, "required": []string{"key", "values"}}},
				}, "required": []string{"custom_template_id", "params"}, "description": "Set format to markdown_template. Provide the approved custom_template_id and params. Each parameter needs a key and a nonempty array of string values. Omit text, parts and attachments."}
		}
	}
	def := harness.DefaultMessageTool()
	def.Version = "astral-4/" + c.Adapter
	def.Parameters = encoded(map[string]any{"type": "object", "additionalProperties": false, "properties": properties})
	def.Description = description + " Check sent and message_ids before retrying. A split send can partially succeed. If sent is null, delivery is unconfirmed."
	return def
}

func validateMessageOptions(c Capabilities, o domain.MessageOptions) error {
	formats := c.MessageFormats
	if len(formats) == 0 {
		formats = []string{"text"}
	}
	if !slices.Contains(formats, o.TextFormat()) {
		return domain.Invalid(fmt.Sprintf("%s does not support message format %q", c.Name, o.TextFormat()))
	}
	if o.Title != "" && (!slices.Contains(c.MessageParameters, "title") || o.TextFormat() != "markdown") {
		return domain.Invalid("title is only supported for Feishu Markdown posts")
	}
	if o.DisableNotification && !slices.Contains(c.MessageParameters, "disable_notification") {
		return domain.Invalid("disable_notification is only supported for Telegram")
	}
	if o.AsDocument && !slices.Contains(c.MessageParameters, "as_document") {
		return domain.Invalid("as_document is only supported for Telegram")
	}
	if o.MarkdownTemplate != nil && (!slices.Contains(c.MessageParameters, "markdown_template") || o.TextFormat() != "markdown_template") {
		return domain.Invalid("markdown_template requires QQ Bot format=markdown_template")
	}
	if o.TextFormat() == "markdown_template" {
		if o.MarkdownTemplate == nil || strings.TrimSpace(o.MarkdownTemplate.ID) == "" {
			return domain.Invalid("a QQ custom_template_id is required")
		}
	}
	return nil
}

type preparedMessage struct {
	domain.MessageOptions
	Parts []domain.OutboxPart
}

func archiveMessageText(record domain.Outbox) string {
	var body strings.Builder
	for _, part := range record.Parts {
		switch part.Type {
		case "text":
			body.WriteString(part.Text)
		case "mention":
			name := part.Name
			if name == "" {
				name = part.UserID
			}
			body.WriteString("@" + strings.TrimPrefix(name, "@"))
		}
	}
	text := body.String()
	if record.MarkdownTemplate != nil {
		var values []string
		for _, param := range record.MarkdownTemplate.Params {
			values = append(values, param.Key+": "+strings.Join(param.Values, "\n"))
		}
		text = "[QQ Markdown template " + record.MarkdownTemplate.ID + "]\n" + strings.Join(values, "\n")
	}
	if record.Title != "" {
		text = record.Title + "\n\n" + text
	}
	return text
}

// Prepare before claiming the intent. The resulting presentation is stored in
// Outbox, so a retry never reparses the source or chooses another format.
func prepareMessages(a Adapter, text string, options domain.MessageOptions) ([]preparedMessage, error) {
	c := a.Capabilities()
	if err := validateMessageOptions(c, options); err != nil {
		return nil, err
	}
	format := options.TextFormat()
	if format == "markdown_template" {
		if text != "" {
			return nil, domain.Invalid("QQ template messages require empty text; put content in template params")
		}
		return []preparedMessage{{MessageOptions: options}}, nil
	}
	var parts []string
	var err error
	if strings.TrimSpace(text) != "" {
		text = presentText(text)
		if format == "text" {
			parts, err = a.SplitText(text)
		} else {
			limit := c.TextLimit
			if c.Adapter == "telegram.bot" {
				limit = 32768
			}
			if c.Adapter == "weixin.ilink" {
				text = weixinMarkdown(text)
			}
			if format == "html" {
				parts, err = splitHTML(text, limit)
			} else {
				parts, err = splitMarkdown(text, limit)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	var result []preparedMessage
	for _, part := range parts {
		result = append(result, preparedMessage{MessageOptions: options, Parts: []domain.OutboxPart{{Type: "text", Text: part}}})
	}
	if len(result) == 0 {
		return nil, domain.Invalid("message text is empty")
	}
	return result, nil
}

func fileMessageOptions(options domain.MessageOptions) domain.MessageOptions {
	return domain.MessageOptions{DisableNotification: options.DisableNotification, AsDocument: options.AsDocument}
}
