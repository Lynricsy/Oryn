-- Notification summary: summarize a finished turn's last reply with a small model before pushing (off by default).

-- name: GetOwnerNotificationSummary :one
SELECT notify_summary, notify_summary_timeout_ms, notify_summary_model, notify_summary_thinking FROM owner WHERE id = 1;

-- name: SetOwnerNotificationSummary :execrows
UPDATE owner SET notify_summary = @notify_summary, notify_summary_timeout_ms = @notify_summary_timeout_ms,
    notify_summary_model = @notify_summary_model, notify_summary_thinking = @notify_summary_thinking
WHERE id = 1;
