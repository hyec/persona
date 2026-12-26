package nodeproto

// SessionSide: the node's session.fork takes `side` with `text` (#19005, node/fork_side.go): a side chat of the
// session, folded under it (parent_agent_id), that knows its conversation and works in its folder with its permission
// mode, without writing to it. A node without it would make a plain branch and drop the question, so the hub refuses
// `side` to it (409 side_unsupported).
const SessionSide = "session_side_v1"

// SessionSideImages: the node's session.fork with `side` accepts `images` (with or without `text`, #42300) and
// forwards them through both the native-fork send and record-based start paths. A node without it would drop the
// images, so the hub refuses image-bearing side requests to it (409 side_images_unsupported).
const SessionSideImages = "session_side_images_v1"

func init() { Announced = append(Announced, SessionSide, SessionSideImages) }
