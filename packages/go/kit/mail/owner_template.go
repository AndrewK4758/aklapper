package mail

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	defaultAdminBaseURL          = "https://admin.andrew-k.us"
	ownerNotificationFooterLead  = "Reply directly to this email to respond to the visitor."
	ownerNotificationSubjectBase = "New contact form submission"
	maxOwnerSubjectRunes         = 120
)

// OwnerNotificationInput holds sanitized contact submission fields for rendering an owner alert email.
type OwnerNotificationInput struct {
	SubmissionID             string
	VisitorName              string
	VisitorEmail             string
	VisitorPhone             string
	Message                  string
	AttachmentName           string
	AttachmentSizeBytes      int64
	VisitorThankYouStatus    string
	VisitorThankYouErrorCode string
	AdminBaseURL             string
	SubmittedAt              time.Time
}

// BuildOwnerNotificationSubject returns a single-line, control-character-free subject capped at 120 runes.
func BuildOwnerNotificationSubject(visitorName string) string {
	cleaned := strings.NewReplacer("\r", " ", "\n", " ", "\x00", "").Replace(visitorName)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if cleaned == "" {
		return ownerNotificationSubjectBase
	}
	full := fmt.Sprintf("%s from %s", ownerNotificationSubjectBase, cleaned)
	runes := []rune(full)
	if len(runes) > maxOwnerSubjectRunes {
		return strings.TrimSpace(string(runes[:maxOwnerSubjectRunes]))
	}
	return full
}

// RenderOwnerNotificationEmail renders the Solar Forge owner notification email in HTML and plain text.
func RenderOwnerNotificationEmail(
	in OwnerNotificationInput,
	cfg ThankYouTemplateConfig,
) (string, string, string, error) {
	subject := BuildOwnerNotificationSubject(in.VisitorName)

	details := []DetailItem{
		{Label: "Name", Value: strings.TrimSpace(in.VisitorName)},
		{Label: "Email", Value: strings.TrimSpace(in.VisitorEmail)},
	}
	if phone := strings.TrimSpace(in.VisitorPhone); phone != "" {
		details = append(details, DetailItem{Label: "Phone", Value: phone})
	}
	if attName := strings.TrimSpace(in.AttachmentName); attName != "" {
		attVal := attName
		if in.AttachmentSizeBytes > 0 {
			attVal = fmt.Sprintf("%s (%d bytes)", attName, in.AttachmentSizeBytes)
		}
		details = append(details, DetailItem{Label: "Attachment", Value: attVal})
	}

	visitorOutcome := strings.TrimSpace(in.VisitorThankYouStatus)
	if visitorOutcome == "" {
		visitorOutcome = "pending"
	}
	if errCode := strings.TrimSpace(in.VisitorThankYouErrorCode); errCode != "" {
		visitorOutcome = fmt.Sprintf("%s (%s)", visitorOutcome, errCode)
	}
	details = append(details, DetailItem{Label: "Visitor Thank-You", Value: visitorOutcome})

	if !in.SubmittedAt.IsZero() {
		details = append(details, DetailItem{
			Label: "Submitted",
			Value: in.SubmittedAt.UTC().Format(time.RFC3339),
		})
	}

	adminBase := strings.TrimRight(strings.TrimSpace(in.AdminBaseURL), "/")
	if adminBase == "" {
		adminBase = defaultAdminBaseURL
	}
	inboxURL := adminBase + "/inbox?selected=" + url.QueryEscape(strings.TrimSpace(in.SubmissionID))

	blocks := []EmailBlock{
		{Kind: BlockHeading, Text: ownerNotificationSubjectBase},
		{Kind: BlockDetails, Details: details},
		{Kind: BlockNote, Text: strings.TrimSpace(in.Message)},
		{Kind: BlockButton, Label: "Open in Admin Inbox", URL: inboxURL},
	}

	htmlBody, textBody, err := renderBlocksEmailWithFooter(subject, blocks, cfg, ownerNotificationFooterLead)
	if err != nil {
		return "", "", "", err
	}
	return subject, htmlBody, textBody, nil
}
