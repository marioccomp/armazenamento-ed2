package oracle

import "testing"

func TestStore(t *testing.T) {
	s := New()
	if _, ok := s.Get(1); ok {
		t.Fatal("Get em store vazio")
	}
	v := []byte("a")
	s.Put(1, v)
	v[0] = 'X' // Put copia
	if got, ok := s.Get(1); !ok || string(got) != "a" {
		t.Fatalf("Get(1) = %q, %v", got, ok)
	}
	s.Put(2, nil)
	if got, ok := s.Get(2); !ok || len(got) != 0 {
		t.Fatalf("valor vazio: Get(2) = %q, %v", got, ok)
	}
	if !s.Delete(1) || s.Delete(1) {
		t.Fatal("Delete deveria devolver true e depois false")
	}
	if s.Len() != 1 || len(s.Keys()) != 1 {
		t.Fatalf("Len = %d, Keys = %v", s.Len(), s.Keys())
	}
}
