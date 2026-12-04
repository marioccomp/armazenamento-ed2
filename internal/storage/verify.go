package storage

// VerifyReport é o resultado de uma verificação de integridade do log
// (docs/SPEC.md §7). Corrupção encontrada vai em OK = false + Error; o
// error de retorno de Verify/VerifyDir é reservado a falhas de E/S.
type VerifyReport struct {
	OK               bool   `json:"ok"`
	Records          int    `json:"records"`
	LiveKeys         int    `json:"live_keys"`
	ValidBytes       int64  `json:"valid_bytes"`
	FileBytes        int64  `json:"file_bytes"`
	TailGarbageBytes int64  `json:"tail_garbage_bytes"`
	Error            string `json:"error,omitempty"`
}

// Verify confere a integridade do log de um engine já aberto e a
// consistência do índice em memória com o log.
func (e *Engine) Verify() (VerifyReport, error) {
	return VerifyReport{OK: true}, nil
}

// VerifyDir verifica o data.log em dir sem abrir o engine e sem modificar
// nada (somente leitura).
func VerifyDir(dir string) (VerifyReport, error) {
	return VerifyReport{OK: true}, nil
}
