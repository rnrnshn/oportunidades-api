-- Student matching (docs/plans/student-matching.md). New user-owned rows cascade on a hard user delete.

-- Portuguese country names as stored in opportunities.country (admin dropdown, pt-PT) mapped to ISO 3166-1 alpha-2.
CREATE TABLE country_names (
  name TEXT PRIMARY KEY,
  code TEXT NOT NULL CHECK (code ~ '^[A-Z]{2}$')
);

CREATE TABLE student_profiles (
  user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  location TEXT,
  country_code TEXT CHECK (country_code ~ '^[A-Z]{2}$'),
  open_to_remote BOOLEAN NOT NULL DEFAULT FALSE,
  degree_level TEXT,
  institution TEXT,
  course TEXT,
  graduation_year INTEGER CHECK (graduation_year IS NULL OR graduation_year BETWEEN 1950 AND 2100),
  areas TEXT[] NOT NULL DEFAULT '{}',
  skills TEXT[] NOT NULL DEFAULT '{}',
  languages TEXT[] NOT NULL DEFAULT '{}',
  experience JSONB NOT NULL DEFAULT '[]'::jsonb,
  summary TEXT,
  consent_at TIMESTAMPTZ,
  consent_version TEXT,
  matching_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  notify_email BOOLEAN NOT NULL DEFAULT FALSE,
  notify_email_enabled_at TIMESTAMPTZ,
  profile_version INTEGER NOT NULL DEFAULT 1,
  match_due_at TIMESTAMPTZ,
  match_request_seq BIGINT NOT NULL DEFAULT 0,
  match_lease_until TIMESTAMPTZ,
  match_attempts INTEGER NOT NULL DEFAULT 0,
  match_last_error TEXT,
  last_matched_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT student_profiles_consent_pair CHECK ((consent_at IS NULL) = (consent_version IS NULL)),
  CONSTRAINT student_profiles_matching_needs_consent CHECK (NOT matching_enabled OR consent_at IS NOT NULL),
  CONSTRAINT student_profiles_email_enabled_at CHECK (NOT notify_email OR notify_email_enabled_at IS NOT NULL)
);

CREATE INDEX student_profiles_match_due_idx ON student_profiles (match_due_at) WHERE match_due_at IS NOT NULL;

CREATE TABLE consent_events (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  action TEXT NOT NULL CHECK (action IN ('given', 'withdrawn', 'deleted')),
  consent_version TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX consent_events_user_created_idx ON consent_events (user_id, created_at DESC);

CREATE TABLE job_sources (
  key TEXT PRIMARY KEY CHECK (key ~ '^[a-z0-9_]+$'),
  name TEXT NOT NULL,
  base_url TEXT NOT NULL,
  allowed_hosts TEXT[] NOT NULL CHECK (cardinality(allowed_hosts) > 0),
  active BOOLEAN NOT NULL DEFAULT FALSE,
  terms_reviewed_at TIMESTAMPTZ,
  terms_notes TEXT,
  last_success_at TIMESTAMPTZ,
  last_error TEXT,
  consecutive_failures INTEGER NOT NULL DEFAULT 0,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT job_sources_active_needs_terms CHECK (NOT active OR terms_reviewed_at IS NOT NULL)
);

CREATE TABLE external_vacancies (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  source_key TEXT NOT NULL REFERENCES job_sources(key),
  url TEXT NOT NULL,
  title TEXT NOT NULL,
  company TEXT,
  location TEXT,
  country_code TEXT CHECK (country_code ~ '^[A-Z]{2}$'),
  is_remote BOOLEAN NOT NULL DEFAULT FALSE,
  area TEXT,
  description TEXT NOT NULL,
  deadline TIMESTAMPTZ,
  content_hash TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'expired', 'hidden', 'promoted')),
  promoted_opportunity_id UUID REFERENCES opportunities(id) ON DELETE SET NULL,
  first_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  expires_at TIMESTAMPTZ,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT external_vacancies_url_unique UNIQUE (url)
);

CREATE INDEX external_vacancies_active_idx ON external_vacancies (first_seen_at DESC) WHERE status = 'active';
CREATE INDEX external_vacancies_source_idx ON external_vacancies (source_key, last_seen_at DESC);

CREATE TABLE matches (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  opportunity_id UUID REFERENCES opportunities(id) ON DELETE CASCADE,
  external_vacancy_id UUID REFERENCES external_vacancies(id) ON DELETE CASCADE,
  score SMALLINT NOT NULL CHECK (score BETWEEN 0 AND 100),
  reason TEXT NOT NULL,
  item_hash TEXT NOT NULL,
  profile_version INTEGER NOT NULL,
  computed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  status TEXT NOT NULL DEFAULT 'new' CHECK (status IN ('new', 'seen', 'dismissed')),
  in_app_notified_at TIMESTAMPTZ,
  digest_date DATE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT matches_one_target CHECK (num_nonnulls(opportunity_id, external_vacancy_id) = 1)
);

CREATE UNIQUE INDEX matches_user_opportunity_unique ON matches (user_id, opportunity_id) WHERE opportunity_id IS NOT NULL;
CREATE UNIQUE INDEX matches_user_external_unique ON matches (user_id, external_vacancy_id) WHERE external_vacancy_id IS NOT NULL;
CREATE INDEX matches_user_list_idx ON matches (user_id, status, score DESC);
CREATE INDEX matches_external_vacancy_idx ON matches (external_vacancy_id) WHERE external_vacancy_id IS NOT NULL;
CREATE INDEX matches_opportunity_idx ON matches (opportunity_id) WHERE opportunity_id IS NOT NULL;

CREATE TABLE saved_external_vacancies (
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  external_vacancy_id UUID NOT NULL REFERENCES external_vacancies(id) ON DELETE CASCADE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (user_id, external_vacancy_id)
);

CREATE INDEX saved_external_vacancies_user_created_idx ON saved_external_vacancies (user_id, created_at DESC);
CREATE INDEX saved_external_vacancies_vacancy_idx ON saved_external_vacancies (external_vacancy_id);

CREATE TABLE notifications (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('matches')),
  title TEXT NOT NULL,
  body TEXT NOT NULL,
  link TEXT,
  dedupe_key TEXT NOT NULL,
  read_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT notifications_user_dedupe_unique UNIQUE (user_id, dedupe_key)
);

CREATE INDEX notifications_user_created_idx ON notifications (user_id, created_at DESC);
CREATE INDEX notifications_user_unread_idx ON notifications (user_id) WHERE read_at IS NULL;

CREATE TABLE worker_runs (
  step TEXT NOT NULL CHECK (step IN ('discover', 'enqueue', 'plan_digests', 'cleanup')),
  run_date DATE NOT NULL,
  status TEXT NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'done', 'failed')),
  lease_until TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  attempts INTEGER NOT NULL DEFAULT 0,
  started_at TIMESTAMPTZ,
  finished_at TIMESTAMPTZ,
  error TEXT,
  PRIMARY KEY (step, run_date)
);

CREATE TABLE digest_deliveries (
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  digest_date DATE NOT NULL,
  match_ids UUID[] NOT NULL CHECK (cardinality(match_ids) > 0),
  subject TEXT NOT NULL,
  html TEXT NOT NULL,
  text TEXT NOT NULL,
  idempotency_key TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'failed', 'uncertain', 'cancelled')),
  resend_id TEXT,
  attempts INTEGER NOT NULL DEFAULT 0,
  first_attempt_at TIMESTAMPTZ,
  last_error TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (user_id, digest_date),
  CONSTRAINT digest_deliveries_idempotency_key_unique UNIQUE (idempotency_key)
);

CREATE INDEX digest_deliveries_sendable_idx ON digest_deliveries (created_at) WHERE status IN ('pending', 'failed');

CREATE TRIGGER student_profiles_set_updated_at
BEFORE UPDATE ON student_profiles
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER job_sources_set_updated_at
BEFORE UPDATE ON job_sources
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER external_vacancies_set_updated_at
BEFORE UPDATE ON external_vacancies
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER matches_set_updated_at
BEFORE UPDATE ON matches
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER notifications_set_updated_at
BEFORE UPDATE ON notifications
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER digest_deliveries_set_updated_at
BEFORE UPDATE ON digest_deliveries
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

-- Seed the country lookup from the admin dropdown names (Intl.DisplayNames pt-PT).
INSERT INTO "country_names" ("name", "code") VALUES
  ('Andorra', 'AD'),
  ('Emirados Árabes Unidos', 'AE'),
  ('Afeganistão', 'AF'),
  ('Antígua e Barbuda', 'AG'),
  ('Albânia', 'AL'),
  ('Arménia', 'AM'),
  ('Angola', 'AO'),
  ('Argentina', 'AR'),
  ('Áustria', 'AT'),
  ('Austrália', 'AU'),
  ('Azerbaijão', 'AZ'),
  ('Bósnia e Herzegovina', 'BA'),
  ('Barbados', 'BB'),
  ('Bangladeche', 'BD'),
  ('Bélgica', 'BE'),
  ('Burquina Faso', 'BF'),
  ('Bulgária', 'BG'),
  ('Barém', 'BH'),
  ('Burundi', 'BI'),
  ('Benim', 'BJ'),
  ('Brunei', 'BN'),
  ('Bolívia', 'BO'),
  ('Brasil', 'BR'),
  ('Baamas', 'BS'),
  ('Butão', 'BT'),
  ('Botsuana', 'BW'),
  ('Bielorrússia', 'BY'),
  ('Belize', 'BZ'),
  ('Canadá', 'CA'),
  ('Congo-Kinshasa', 'CD'),
  ('República Centro-Africana', 'CF'),
  ('Congo-Brazzaville', 'CG'),
  ('Suíça', 'CH'),
  ('Côte d’Ivoire (Costa do Marfim)', 'CI'),
  ('Chile', 'CL'),
  ('Camarões', 'CM'),
  ('China', 'CN'),
  ('Colômbia', 'CO'),
  ('Costa Rica', 'CR'),
  ('Cuba', 'CU'),
  ('Cabo Verde', 'CV'),
  ('Chipre', 'CY'),
  ('Chéquia', 'CZ'),
  ('Alemanha', 'DE'),
  ('Jibuti', 'DJ'),
  ('Dinamarca', 'DK'),
  ('Domínica', 'DM'),
  ('República Dominicana', 'DO'),
  ('Argélia', 'DZ'),
  ('Equador', 'EC'),
  ('Estónia', 'EE'),
  ('Egito', 'EG'),
  ('Eritreia', 'ER'),
  ('Espanha', 'ES'),
  ('Etiópia', 'ET'),
  ('Finlândia', 'FI'),
  ('Fiji', 'FJ'),
  ('Micronésia', 'FM'),
  ('França', 'FR'),
  ('Gabão', 'GA'),
  ('Reino Unido', 'GB'),
  ('Granada', 'GD'),
  ('Geórgia', 'GE'),
  ('Gana', 'GH'),
  ('Gâmbia', 'GM'),
  ('Guiné', 'GN'),
  ('Guiné Equatorial', 'GQ'),
  ('Grécia', 'GR'),
  ('Guatemala', 'GT'),
  ('Guiné-Bissau', 'GW'),
  ('Guiana', 'GY'),
  ('Honduras', 'HN'),
  ('Croácia', 'HR'),
  ('Haiti', 'HT'),
  ('Hungria', 'HU'),
  ('Indonésia', 'ID'),
  ('Irlanda', 'IE'),
  ('Israel', 'IL'),
  ('Índia', 'IN'),
  ('Iraque', 'IQ'),
  ('Irão', 'IR'),
  ('Islândia', 'IS'),
  ('Itália', 'IT'),
  ('Jamaica', 'JM'),
  ('Jordânia', 'JO'),
  ('Japão', 'JP'),
  ('Quénia', 'KE'),
  ('Quirguistão', 'KG'),
  ('Camboja', 'KH'),
  ('Quiribáti', 'KI'),
  ('Comores', 'KM'),
  ('São Cristóvão e Neves', 'KN'),
  ('Coreia do Norte', 'KP'),
  ('Coreia do Sul', 'KR'),
  ('Koweit', 'KW'),
  ('Cazaquistão', 'KZ'),
  ('Laos', 'LA'),
  ('Líbano', 'LB'),
  ('Santa Lúcia', 'LC'),
  ('Listenstaine', 'LI'),
  ('Sri Lanca', 'LK'),
  ('Libéria', 'LR'),
  ('Lesoto', 'LS'),
  ('Lituânia', 'LT'),
  ('Luxemburgo', 'LU'),
  ('Letónia', 'LV'),
  ('Líbia', 'LY'),
  ('Marrocos', 'MA'),
  ('Mónaco', 'MC'),
  ('Moldávia', 'MD'),
  ('Montenegro', 'ME'),
  ('Madagáscar', 'MG'),
  ('Ilhas Marshall', 'MH'),
  ('Macedónia do Norte', 'MK'),
  ('Mali', 'ML'),
  ('Mianmar (Birmânia)', 'MM'),
  ('Mongólia', 'MN'),
  ('Mauritânia', 'MR'),
  ('Malta', 'MT'),
  ('Maurícia', 'MU'),
  ('Maldivas', 'MV'),
  ('Maláui', 'MW'),
  ('México', 'MX'),
  ('Malásia', 'MY'),
  ('Moçambique', 'MZ'),
  ('Namíbia', 'NA'),
  ('Níger', 'NE'),
  ('Nigéria', 'NG'),
  ('Nicarágua', 'NI'),
  ('Países Baixos', 'NL'),
  ('Noruega', 'NO'),
  ('Nepal', 'NP'),
  ('Nauru', 'NR'),
  ('Nova Zelândia', 'NZ'),
  ('Omã', 'OM'),
  ('Panamá', 'PA'),
  ('Peru', 'PE'),
  ('Papua-Nova Guiné', 'PG'),
  ('Filipinas', 'PH'),
  ('Paquistão', 'PK'),
  ('Polónia', 'PL'),
  ('Territórios palestinianos', 'PS'),
  ('Portugal', 'PT'),
  ('Palau', 'PW'),
  ('Paraguai', 'PY'),
  ('Catar', 'QA'),
  ('Roménia', 'RO'),
  ('Sérvia', 'RS'),
  ('Rússia', 'RU'),
  ('Ruanda', 'RW'),
  ('Arábia Saudita', 'SA'),
  ('Ilhas Salomão', 'SB'),
  ('Seicheles', 'SC'),
  ('Sudão', 'SD'),
  ('Suécia', 'SE'),
  ('Singapura', 'SG'),
  ('Eslovénia', 'SI'),
  ('Eslováquia', 'SK'),
  ('Serra Leoa', 'SL'),
  ('São Marinho', 'SM'),
  ('Senegal', 'SN'),
  ('Somália', 'SO'),
  ('Suriname', 'SR'),
  ('Sudão do Sul', 'SS'),
  ('São Tomé e Príncipe', 'ST'),
  ('Salvador', 'SV'),
  ('Síria', 'SY'),
  ('Essuatíni', 'SZ'),
  ('Chade', 'TD'),
  ('Togo', 'TG'),
  ('Tailândia', 'TH'),
  ('Tajiquistão', 'TJ'),
  ('Timor-Leste', 'TL'),
  ('Turquemenistão', 'TM'),
  ('Tunísia', 'TN'),
  ('Tonga', 'TO'),
  ('Turquia', 'TR'),
  ('Trindade e Tobago', 'TT'),
  ('Tuvalu', 'TV'),
  ('Taiwan', 'TW'),
  ('Tanzânia', 'TZ'),
  ('Ucrânia', 'UA'),
  ('Uganda', 'UG'),
  ('Estados Unidos', 'US'),
  ('Uruguai', 'UY'),
  ('Usbequistão', 'UZ'),
  ('Cidade do Vaticano', 'VA'),
  ('São Vicente e Granadinas', 'VC'),
  ('Venezuela', 'VE'),
  ('Vietname', 'VN'),
  ('Vanuatu', 'VU'),
  ('Samoa', 'WS'),
  ('Iémen', 'YE'),
  ('África do Sul', 'ZA'),
  ('Zâmbia', 'ZM'),
  ('Zimbabué', 'ZW');
