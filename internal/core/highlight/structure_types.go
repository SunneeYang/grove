package highlight

type SyntaxToken struct {
	Kind, Text         string
	Start, End         int // Inclusive 1-based lines.
	ByteStart, ByteEnd uint32
	Comment            bool
}

type NamedScope struct {
	Kind, Name, Parent string
	Start, End         int
	ByteStart, ByteEnd uint32
}

type SyntaxDocument struct {
	Language string
	Tokens   []SyntaxToken
	Scopes   []NamedScope
}

const (
	MaxStructureBytes = 500 << 10
	maxSyntaxLines    = 10_000
	maxSyntaxDepth    = 256
)
