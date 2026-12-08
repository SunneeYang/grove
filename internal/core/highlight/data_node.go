package highlight

// DataNode preserves source location while projecting a document into maps, arrays and scalars.
type DataNode struct {
	Value any
	Line  int
}
