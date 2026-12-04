package oracle

// Store é um mapa chave → valor em memória com a mesma semântica do
// storage.Engine: Get distingue valor vazio de chave inexistente, e Delete
// devolve se a chave existia.
type Store struct {
	m map[uint64]string
}

// New devolve um Store vazio.
func New() *Store {
	return &Store{m: make(map[uint64]string)}
}

// Put grava (ou sobrescreve) key = value. O valor é copiado.
func (s *Store) Put(key uint64, value []byte) {
	s.m[key] = string(value)
}

// Get devolve o valor de key e se ela existe.
func (s *Store) Get(key uint64) ([]byte, bool) {
	v, ok := s.m[key]
	if !ok {
		return nil, false
	}
	return []byte(v), true
}

// Delete remove key e devolve se ela existia.
func (s *Store) Delete(key uint64) bool {
	_, ok := s.m[key]
	delete(s.m, key)
	return ok
}

// Len devolve o número de chaves.
func (s *Store) Len() int {
	return len(s.m)
}

// Keys devolve as chaves, em ordem arbitrária.
func (s *Store) Keys() []uint64 {
	keys := make([]uint64, 0, len(s.m))
	for k := range s.m {
		keys = append(keys, k)
	}
	return keys
}
