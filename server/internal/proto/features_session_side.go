package proto

// FeatureSessionSide: the hub takes `side` on POST /api/v1/sessions/{mid}/{sid}/fork (#19005): a side chat of an
// Agent session that shares its context and tools and folds under it (docs/protocol/protocol.md "Side chats"). A
// computer whose node is too old for it answers 409 side_unsupported. Clients offer "Ask on the side…" only on a hub
// that lists it.
const FeatureSessionSide = "session_side"

// FeatureSessionSideImages: the hub accepts `images` (with or without `text`) on `side` requests to
// POST /api/v1/sessions/{mid}/{sid}/fork (#42300) and forwards them only to nodes that announce
// nodeproto.SessionSideImages (refusing older nodes with 409 side_images_unsupported instead of silently dropping
// images). Clients send first-turn images on an Agent side chat only when the hub lists it.
const FeatureSessionSideImages = "session_side_images"

func init() { Features = append(Features, FeatureSessionSide, FeatureSessionSideImages) }
