package usecase

import (
	"context"
	"io"
	"time"
	"mime/multipart"

	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-shared/dtos"
)

type ProfileClient interface {
	// Both give the users by id, without those not found.
	GetBriefs(ctx context.Context, ids []string) (map[string]dtos.UserBrief, error)
	GetBriefsByUsernames(ctx context.Context, usernames []string) (map[string]dtos.UserBrief, error)
}

type ProfileBroker interface {
	UpdateStats(ctx context.Context, stat map[string]int, statName dtos.UserStatName) error
}

type ImageUploader interface {
	Upload(file *multipart.FileHeader, subdir string) (string, error)
}

// FileStorage keeps private files under opaque keys.
type FileStorage interface {
	Save(key string, src io.Reader) (int64, error)
	Open(key string) (io.ReadSeekCloser, error)
	Delete(key string) error
	ListOlder(before time.Time) ([]string, error)
}

type GameSystemsRepository interface {
	GetAll(ctx context.Context) ([]dtos.GameSystem, error)
	GetCurated(ctx context.Context) ([]dtos.GameSystem, error)
	Search(ctx context.Context, q string) ([]dtos.GameSystem, error)
	AddGameSystem(ctx context.Context, params *infrastructure.CreateGameSystemParams) (*dtos.GameSystem, error)
}

type SessionRepository interface {
	// sessions
	List(ctx context.Context, p infrastructure.ListSessionsParams, v *entities.Viewer) ([]dtos.Session, string, error)
	GetByID(ctx context.Context, id string) (*dtos.Session, error)
	ListCampaignRefs(ctx context.Context, sessionIDs []string, v *entities.Viewer) (map[string]dtos.SessionCampaignRef, error)
	GetViewerMemberships(ctx context.Context, sessionIDs []string, userID string) (map[string]dtos.SessionMembership, error)
	Create(ctx context.Context, p *infrastructure.CreateSessionParams) (*dtos.Session, error)
	Update(ctx context.Context, id string, p *infrastructure.UpdateSessionParams) (*dtos.Session, error)
	Delete(ctx context.Context, id string) error
	UpdateStatus(ctx context.Context, id string, status dtos.SessionStatus) error

	// players
	ListPlayers(ctx context.Context, sessionID string) ([]dtos.SessionPlayer, error)
	// Join tells whether the player was not in yet, AddPlayers which of them.
	Join(ctx context.Context, sessionID, playerID string) (bool, error)
	AddPlayers(ctx context.Context, sessionID string, playerIDs []string) ([]string, error)
	Leave(ctx context.Context, sessionID, playerID string) error
	Kick(ctx context.Context, sessionID, playerID string) error
	SetCharacter(ctx context.Context, sessionID, playerID string, characterID *string) error
	IsPlayer(ctx context.Context, sessionID, userID string) (bool, error)

	// applications
	CreateApplication(ctx context.Context, p *infrastructure.CreateApplicationParams) (*dtos.SessionApplication, error)
	ListApplications(ctx context.Context, sessionID string) ([]dtos.SessionApplication, error)
	GetApplication(ctx context.Context, applicationID string) (*dtos.SessionApplication, error)
	ResolveApplication(ctx context.Context, applicationID string, status dtos.SessionApplicationStatus) error

	// files
	ListFiles(ctx context.Context, sessionID string) ([]dtos.SessionFile, error)
	AddFile(ctx context.Context, p *infrastructure.AddSessionFileParams) (*dtos.SessionFile, error)
	GetFile(ctx context.Context, fileID string) (*dtos.SessionFile, error)
	DeleteFile(ctx context.Context, fileID string) error

	// comments
	ListComments(ctx context.Context, sessionID string) ([]dtos.SessionCommentary, error)
	AddComment(ctx context.Context, p *infrastructure.AddCommentParams) (*dtos.SessionCommentary, error)
	GetComment(ctx context.Context, commentID string) (*dtos.SessionCommentary, error)
	UpdateComment(ctx context.Context, commentID, text string) (*dtos.SessionCommentary, error)
	DeleteComment(ctx context.Context, commentID string) error

	// internal
	GetSystemStats(ctx context.Context, masterIDs []string) (map[string][]dtos.SystemStat, error)
	GetNextSessions(ctx context.Context, masterIDs []string) (map[string]*dtos.NextSession, error)
	CountMasterStat(ctx context.Context, masterId string) (int, error)
	CountPlayersStats(ctx context.Context, sessionId string) (map[string]int, error)
}

type CampaignRepository interface {
	List(ctx context.Context, p infrastructure.ListCampaignsParams) ([]dtos.Campaign, string, error)
	GetByID(ctx context.Context, id string) (*dtos.Campaign, error)
	Create(ctx context.Context, p *infrastructure.CreateCampaignParams) (*dtos.Campaign, error)
	Update(ctx context.Context, id string, p *infrastructure.UpdateCampaignParams) (*dtos.Campaign, error)
	Delete(ctx context.Context, id string) error
	UpdateStatus(ctx context.Context, id string, status dtos.CampaignStatus) error

	ListSessionTies(ctx context.Context, campaignID string, v *entities.Viewer) ([]dtos.CampaignSessionTie, error)
	ListSessions(ctx context.Context, campaignID string, v *entities.Viewer) ([]dtos.Session, error)
	TieSession(ctx context.Context, p *infrastructure.TieSessionParams) error
	EditTie(ctx context.Context, p *infrastructure.EditTieParams) (*dtos.CampaignSessionTie, error)
	UntieSession(ctx context.Context, campaignID, sessionID string) error
	ReorderSessions(ctx context.Context, campaignID string, orderedSessionIDs []string) error
	ListTiedSessionIDs(ctx context.Context, campaignID string) ([]string, error)

	IsCampaignMember(ctx context.Context, campaignID, userID string) (bool, error)
	ListPlayers(ctx context.Context, campaignID string) ([]dtos.SessionPlayer, error)
}

type ChatRepository interface {
	InitGeneralChat(ctx context.Context, sessionID string, scope dtos.SessionType) error
	LockSession(ctx context.Context, sessionID string) error
	ListRoomUsers(ctx context.Context, sessionID string) ([]string, error)
	ListChatMembers(ctx context.Context, chatID string) ([]dtos.ChatMember, error)
	ListMemberIDs(ctx context.Context, chatID string) ([]string, error)
	ListChatUsers(ctx context.Context, chatIDs []string) ([]string, error)
	CreateGroupChat(ctx context.Context, p *infrastructure.CreateGroupChatParams) (string, error)
	OpenDirectChat(ctx context.Context, sessionID, userID, otherID string) (string, error)
	GetSessionChat(ctx context.Context, sessionID, chatID, userID string) (*dtos.ChatSummary, error)
	MoveSessionChats(ctx context.Context, sessionID, campaignID string, carry bool) error
	RestoreSessionChats(ctx context.Context, sessionID string) ([]infrastructure.GroupDeparture, error)
	KeepCarriedChats(ctx context.Context, sessionID string) error
	ListSessionChats(ctx context.Context, sessionID, userID string) ([]dtos.ChatSummary, error)
	CanAccessChat(ctx context.Context, chatID, userID string) (bool, error)
	CanWrite(ctx context.Context, chatID, userID string) (bool, error)
	GetSendPermission(ctx context.Context, chatID, userID string) (bool, error)
	GetReplySnippet(ctx context.Context, chatID, messageID string) (*dtos.ReplySnippet, error)
	GetGeneralChat(ctx context.Context, sessionID string) (chatID, sessionTitle string, err error)
	SaveEvent(ctx context.Context, chatID string, event *dtos.ChatEvent) (*dtos.MessagePayload, error)
	SaveMessage(ctx context.Context, p *infrastructure.SaveMessageParams) (*dtos.MessagePayload, error)
	GetMessageByID(ctx context.Context, chatID, messageID string) (*dtos.MessagePayload, error)
	ListMessages(ctx context.Context, p *infrastructure.ListMessagesParams) ([]dtos.MessagePayload, error)
	AddMembers(ctx context.Context, chatID string, userIDs []string) error
	SyncChatMembers(ctx context.Context, sessionID string) error
	RemoveFromCampaignChats(ctx context.Context, sessionID string) ([]infrastructure.GroupDeparture, error)
	RemovePlayerFromChats(ctx context.Context, sessionID, playerID string) ([]infrastructure.GroupDeparture, error)
	GetPermissions(ctx context.Context, chatID, userID string) (*dtos.ChatPermissions, error)
	GetMessageOwner(ctx context.Context, chatID, messageID string) (senderID string, isRoll bool, err error)
	EditMessage(ctx context.Context, in *infrastructure.EditMessageParams) (*dtos.MessagePayload, error)
	ListPinned(ctx context.Context, chatID string) ([]dtos.PinPayload, error)
	SetPinned(ctx context.Context, chatID, messageID string, pinned bool, actorID string) (*dtos.PinPayload, error)
	DeleteMessage(ctx context.Context, chatID, messageID string) ([]string, error)
	AddAttachment(ctx context.Context, p *infrastructure.AddAttachmentParams) error
	GetSentAttachment(ctx context.Context, chatID, fileID string) (*dtos.Attachment, error)
	DeleteUnsentAttachments(ctx context.Context, before time.Time) error
	ListKnownAttachments(ctx context.Context, ids []string) ([]string, error)
	DeleteUnsentAttachment(ctx context.Context, chatID, fileID, uploaderID string) error
}