-- Sessions and campaigns created before chats existed have none, and membership
-- was not carried over when sessions were tied or untied. Only adds rows.

INSERT INTO chats (campaign_id, kind)
SELECT id, 'general' FROM campaigns
ON CONFLICT (campaign_id) WHERE kind = 'general' AND campaign_id IS NOT NULL
DO NOTHING;

-- Tied sessions use their campaign's chat; their own is created on untie.
INSERT INTO chats (session_id, kind)
SELECT s.id, 'general' FROM sessions s
WHERE NOT EXISTS (SELECT 1 FROM campaign_sessions cs WHERE cs.session_id = s.id)
ON CONFLICT (session_id) WHERE kind = 'general' AND session_id IS NOT NULL
DO UPDATE SET archived_at = NULL;

INSERT INTO chat_members (chat_id, user_id, role)
SELECT c.id, COALESCE(s.master_id, cmp.master_id), 'owner'
FROM chats c
LEFT JOIN sessions s ON s.id = c.session_id
LEFT JOIN campaigns cmp ON cmp.id = c.campaign_id
WHERE c.kind = 'general'
  AND NOT EXISTS (SELECT 1 FROM chat_members m WHERE m.chat_id = c.id AND m.role = 'owner')
ON CONFLICT (chat_id, user_id) DO NOTHING;

INSERT INTO chat_role_permissions (chat_id, role)
SELECT c.id, r.role
FROM chats c
CROSS JOIN (VALUES ('member'::chat_member_role), ('admin'::chat_member_role)) AS r(role)
WHERE c.kind = 'general'
ON CONFLICT (chat_id, role) DO NOTHING;

-- Active players into the chat currently in effect for their session.
INSERT INTO chat_members (chat_id, user_id, role)
SELECT c.id, sp.player_id, 'member'
FROM session_players sp
LEFT JOIN campaign_sessions cs ON cs.session_id = sp.session_id
JOIN chats c ON c.kind = 'general' AND (
    c.campaign_id = cs.campaign_id
    OR (cs.campaign_id IS NULL AND c.session_id = sp.session_id AND c.archived_at IS NULL)
)
WHERE sp.status = 'active'
ON CONFLICT (chat_id, user_id) DO NOTHING;
