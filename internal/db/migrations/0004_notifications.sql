-- "Your paper has been delivered!" on the reader's phone, through ntfy
-- (https://ntfy.sh or a self-hosted server). paper_url is the address the
-- reader used when they set it up, so tapping the notification opens the
-- paper the same way they reach it (LAN name or Tailscale name).
CREATE TABLE notify_settings (
    user_id    TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    url        TEXT NOT NULL CHECK (length(url) BETWEEN 1 AND 500),
    deliver_at TEXT NOT NULL DEFAULT '' CHECK (deliver_at = '' OR deliver_at GLOB '[0-2][0-9]:[0-5][0-9]'),
    paper_url  TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL
);
