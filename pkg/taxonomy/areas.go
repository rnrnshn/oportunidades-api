// Package taxonomy holds the fixed value lists shared by the matching features.
package taxonomy

import "encoding/json"

// Areas match the dashboard's opportunity areas and the /perfil area selector, so
// catalogue items, web vacancies and student profiles compare like with like.
var Areas = []string{
	"Agricultura e Veterinária", "Ambiente e Recursos Naturais", "Arquitectura e Construção", "Artes e Design",
	"Ciências Naturais", "Ciências Sociais e Humanas", "Comunicação e Jornalismo", "Direito",
	"Economia, Gestão e Finanças", "Educação", "Engenharia", "Saúde e Medicina", "Tecnologia e Informática",
}

// AreasJSON is Areas as a JSON array, for enum constraints in LLM output schemas.
func AreasJSON() string {
	raw, _ := json.Marshal(Areas)
	return string(raw)
}
