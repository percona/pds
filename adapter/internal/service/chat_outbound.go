package service

import (
	"context"
	"regexp"
	"strings"
)

var (
	outboundURL       = regexp.MustCompile(`(?i)\b(?:https?|slack|mailto):(?://)?[^\s<>()]+`)
	outboundBroadcast = regexp.MustCompile(`(?i)<[!@#][^>]*>|@(here|channel|everyone)\b`)
	outboundMarkdown  = regexp.MustCompile(`(!?)\[([^\]]*)\]\(([^)\s]*)[^)]*\)`)
)

// openConstructSpan bounds how far back a link or a mention that has begun is
// looked for, so a stray bracket cannot hold a stream for long.
const openConstructSpan = 256

// ChatOutbound is the one exit every message to a chat platform leaves by,
// notifications included. Whatever composed a message, nothing leaves with a
// credential in it, a link that is not the control plane's own, or a mention of
// everyone.
type ChatOutbound struct {
	platform  ChatPlatform
	publicURL string
}

// NewChatOutbound returns the exit for a platform. publicURL is the control
// plane's own address, the only one a link may point to.
func NewChatOutbound(platform ChatPlatform, publicURL string) *ChatOutbound {
	return &ChatOutbound{platform: platform, publicURL: strings.ToLower(strings.TrimRight(strings.TrimSpace(publicURL), "/"))}
}

// Post filters a message and posts it, returning the reference to edit it by.
func (o *ChatOutbound) Post(ctx context.Context, token, channel string, card ChatCard) (string, error) {
	return o.platform.Post(ctx, token, channel, o.clean(card))
}

// Update filters a message and replaces the one the reference names.
func (o *ChatOutbound) Update(ctx context.Context, token, channel, ref string, card ChatCard) error {
	return o.platform.Update(ctx, token, channel, ref, o.clean(card))
}

// Reply filters a line of text and adds it to a message's thread.
func (o *ChatOutbound) Reply(ctx context.Context, token, channel, ref, text string) error {
	return o.platform.Reply(ctx, token, channel, ref, o.text(text))
}

// Show posts facts in a thread with every text filtered. A button keeps its
// link only when it points into the control plane.
func (o *ChatOutbound) Show(ctx context.Context, to ChatTarget, facts ChatFacts) error {
	out := ChatFacts{Text: o.text(facts.Text), Context: o.text(facts.Context)}
	for _, group := range facts.Groups {
		clean := ChatFieldGroup{Title: o.text(group.Title)}
		for _, field := range group.Fields {
			clean.Fields = append(clean.Fields, ChatField{Name: o.text(field.Name), Value: o.text(field.Value)})
		}
		out.Groups = append(out.Groups, clean)
	}
	for _, button := range facts.Buttons {
		if button.ApprovalID != "" || o.own(button.URL) {
			out.Buttons = append(out.Buttons, ChatFactButton{Label: o.text(button.Label), URL: button.URL, ApprovalID: button.ApprovalID, Approve: button.Approve})
		}
	}

	return o.platform.Show(ctx, to, out)
}

func (o *ChatOutbound) clean(card ChatCard) ChatCard {
	out := ChatCard{Heading: o.text(card.Heading), Text: o.text(card.Text)}
	for _, field := range card.Fields {
		out.Fields = append(out.Fields, ChatField{Name: o.text(field.Name), Value: o.text(field.Value)})
	}
	if card.Button != nil && o.own(card.Button.URL) {
		out.Button = &ChatButton{Label: o.text(card.Button.Label), URL: card.Button.URL}
	}

	for _, action := range card.Actions {
		out.Actions = append(out.Actions, ChatCardAction{ID: action.ID, Label: o.text(action.Label), Value: action.Value})
	}

	return out
}

// text takes a credential, a foreign link and a mention of everyone out of
// text. A foreign address stays readable, without its scheme, and so is no
// longer a link.
func (o *ChatOutbound) text(text string) string {
	text = redactCredentials(text)
	text = outboundMarkdown.ReplaceAllStringFunc(text, func(link string) string {
		parts := outboundMarkdown.FindStringSubmatch(link)
		if o.own(parts[3]) {
			return link
		}
		if parts[1] == "!" {
			return ""
		}

		return parts[2]
	})
	text = outboundURL.ReplaceAllStringFunc(text, func(link string) string {
		if o.own(link) {
			return link
		}

		return strings.TrimPrefix(link[strings.Index(link, ":")+1:], "//")
	})

	return outboundBroadcast.ReplaceAllStringFunc(text, func(mention string) string {
		if strings.HasPrefix(mention, "<") {
			return ""
		}

		return strings.TrimPrefix(mention, "@")
	})
}

// own reports whether a link points into the control plane's own address. A
// host that only starts with it, or one it is the userinfo of, is not.
func (o *ChatOutbound) own(link string) bool {
	if o.publicURL == "" {
		return false
	}
	rest, ok := strings.CutPrefix(strings.ToLower(link), o.publicURL)

	return ok && (rest == "" || strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "?") || strings.HasPrefix(rest, "#"))
}

// PostCard filters a card and posts it in a person's conversation.
func (o *ChatOutbound) PostCard(ctx context.Context, to ChatTarget, card ChatCard) (string, error) {
	return o.platform.PostCard(ctx, to, o.clean(card))
}

// UpdateCard filters a card and replaces the one the reference names.
func (o *ChatOutbound) UpdateCard(ctx context.Context, to ChatTarget, ref string, card ChatCard) error {
	return o.platform.UpdateCard(ctx, to, ref, o.clean(card))
}

// Whisper shows a person a line only they see, after the same filter.
func (o *ChatOutbound) Whisper(ctx context.Context, to ChatTarget, text string) error {
	return o.platform.Whisper(ctx, to, o.text(text))
}

// Say posts one message to a person where they asked, after the same filter.
func (o *ChatOutbound) Say(ctx context.Context, to ChatTarget, text string) error {
	return o.platform.Say(ctx, to, o.text(text))
}

// OfferConnect shows a person the Connect button for a link the control plane
// made. The text is filtered; the link is the control plane's own and never
// holds anything a person or a database wrote.
func (o *ChatOutbound) OfferConnect(ctx context.Context, to ChatTarget, text, link string) error {
	return o.platform.OfferConnect(ctx, to, o.text(text), link)
}

// ShowHome replaces a person's home view with its names and sentences filtered.
func (o *ChatOutbound) ShowHome(ctx context.Context, workspaceID, userID string, home ChatHome) error {
	home.Username, home.Team, home.Notice = o.text(home.Username), o.text(home.Team), o.text(home.Notice)

	return o.platform.ShowHome(ctx, workspaceID, userID, home)
}

// SetStatus shows a status line in the conversation after the same filter.
func (o *ChatOutbound) SetStatus(ctx context.Context, to ChatTarget, status string) error {
	return o.platform.SetStatus(ctx, to, o.text(status))
}

// OpenStream starts a streamed message whose every piece passes the same
// filter. A piece is never split inside a word, so a link or a credential is
// seen whole.
func (o *ChatOutbound) OpenStream(ctx context.Context, to ChatTarget) (ChatStream, error) {
	stream, err := o.platform.OpenStream(ctx, to)
	if err != nil {
		return nil, err
	}

	return &filteredStream{out: o, stream: stream}, nil
}

// ResumeStream finds a message an earlier process left open, with the same
// filter on what is added to it.
func (o *ChatOutbound) ResumeStream(ctx context.Context, ref string) (ChatStream, error) {
	stream, err := o.platform.ResumeStream(ctx, ref)
	if err != nil {
		return nil, err
	}

	return &filteredStream{out: o, stream: stream}, nil
}

// filteredStream holds back text that could be the start of something the
// filter removes, so a link, a mention or a credential split across pieces is
// seen whole. Whatever is held goes out filtered when the stream stops.
type filteredStream struct {
	out     *ChatOutbound
	stream  ChatStream
	pending string
}

func (f *filteredStream) Append(ctx context.Context, text string) error {
	f.pending += text
	cut := safePrefix(f.pending)
	if i := openConstruct(f.pending[:cut]); i >= 0 {
		cut = i
	}
	if cut == 0 {
		return nil
	}
	piece := f.pending[:cut]
	f.pending = f.pending[cut:]

	return f.stream.Append(ctx, f.out.text(piece))
}

func (f *filteredStream) Stop(ctx context.Context) error {
	if f.pending != "" {
		rest := f.pending
		f.pending = ""
		if err := f.stream.Append(ctx, f.out.text(rest)); err != nil {
			return err
		}
	}

	return f.stream.Stop(ctx)
}

func (f *filteredStream) Ref() string { return f.stream.Ref() }

// openConstruct is where a mention or a markdown link that has not ended
// begins near the end of text, or -1.
func openConstruct(text string) int {
	start := max(0, len(text)-openConstructSpan)
	tail := text[start:]
	cut := -1
	if i := strings.LastIndex(tail, "<"); i >= 0 && !strings.Contains(tail[i:], ">") {
		cut = start + i
	}
	if i := strings.LastIndex(tail, "["); i >= 0 && !strings.Contains(tail[i:], ")") {
		if i > 0 && tail[i-1] == '!' {
			i--
		}
		if cut < 0 || start+i < cut {
			cut = start + i
		}
	}

	return cut
}
