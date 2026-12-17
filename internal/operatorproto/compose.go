package operatorproto

// DefaultFile is the compose file a verb reads when -f is not given.
const DefaultFile = "Tariboycompose.yaml"

// LegacyFile is the earlier default name, read when DefaultFile is absent.
const LegacyFile = "tariboy-compose.yaml"

// DefaultTail is how many events `compose logs` asks for per member.
const DefaultTail = 200

// Verbs lists every compose verb in the order its usage names them.
var Verbs = []string{"up", "down", "start", "stop", "restart", "kill", "exec", "ps", "status", "logs", "build", "rm", "validate", "pack", "unpack", "archive", "import"}
