package protocol

// VerifyReport é uma cópia PROVISÓRIA do storage.VerifyReport, que a Pessoa B
// ainda vai criar na branch storage. Quando ele chegar na main, este tipo
// vira um alias (type VerifyReport = storage.VerifyReport) ou é removido e o
// protocolo passa a usar o do storage direto (Etapa A5).
type VerifyReport struct {
	OK               bool
	Records          int
	LiveKeys         int
	ValidBytes       int64
	FileBytes        int64
	TailGarbageBytes int64
	Err              string
}

// verifier é o que o protocolo precisa para responder a op verify. É uma
// interface pequena para trocar o stub pelo Engine.Verify real sem mexer no
// resto do protocolo.
type verifier interface {
	Verify() (VerifyReport, error)
}

// stubVerifier sempre responde que o log está íntegro. Usado só enquanto o
// Engine.Verify real não existe.
type stubVerifier struct{}

func (stubVerifier) Verify() (VerifyReport, error) {
	return VerifyReport{OK: true}, nil
}
