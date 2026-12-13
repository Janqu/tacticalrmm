-- KI-Skills: gespeicherte Abläufe, die ein Nutzer im KI-Chat mit /<slug>
-- startet und die MCP-Clients als Prompts sehen. owner_id NULL = für alle.

CREATE TABLE IF NOT EXISTS qdt_ai_skill (
  id bigserial PRIMARY KEY,
  slug text NOT NULL CHECK (slug ~ '^[a-z0-9][a-z0-9-]{1,47}$'),
  title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 120),
  description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 500),
  instructions text NOT NULL CHECK (char_length(instructions) BETWEEN 1 AND 20000),
  parameters jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(parameters) = 'array' AND jsonb_array_length(parameters) <= 10),
  allowed_tools text[] NOT NULL DEFAULT '{}',
  owner_id integer REFERENCES accounts_user(id) ON DELETE CASCADE,
  enabled boolean NOT NULL DEFAULT true,
  created_by varchar(150) NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  version bigint NOT NULL DEFAULT 1
);
CREATE UNIQUE INDEX IF NOT EXISTS qdt_ai_skill_owner_slug ON qdt_ai_skill (COALESCE(owner_id, 0), slug);

INSERT INTO qdt_ai_skill (slug, title, description, instructions, parameters, allowed_tools, created_by) VALUES
('geraet-pruefen', 'Gerät prüfen', 'Gesundheitscheck eines Geräts: Status, Alarme, Checks, Updates und auffällige Software.',
 E'Prüfe das Gerät "{{geraet}}".\n1. list_agents, um den Namen in eine agent_id aufzulösen; bei mehreren Treffern kurz nachfragen.\n2. get_agent und ping_agent: online/offline, Betriebssystem, Laufzeit, freier Speicher, ausstehender Neustart. Ist es offline, sag das und prüfe nur, was ohne Verbindung geht.\n3. list_alerts (Treffer dieses Geräts) und list_checks: offene Alarme und fehlschlagende Checks.\n4. list_windows_updates: ausstehende oder fehlgeschlagene Updates.\n5. list_software: auffällige, sehr alte oder doppelt installierte Programme.\nErgebnis kurz: Gesamtzustand in einem Satz, dann höchstens fünf Punkte mit Befund und Empfehlung. Ändere nichts.',
 '[{"name":"geraet","description":"Hostname des Geräts","required":true,"default":""}]',
 '{list_agents,get_agent,ping_agent,list_alerts,list_checks,list_windows_updates,list_software,get_event_log}', 'system'),
('software-veraltet', 'Veraltete Software finden', 'Findet ältere Versionen eines Programms im ganzen Bestand, nach Kunde gruppiert.',
 E'Suche mit search_software nach "{{name}}".\nErmittle die neueste im Bestand gesehene Version (nicht die neueste des Herstellers) und liste alle Geräte mit älteren Versionen, gruppiert nach Kunde: Kunde, Anzahl, dann Gerät und Version. Geräte mit der neuesten Version nur zählen. Ändere nichts.',
 '[{"name":"name","description":"Programmname, z. B. Chrome","required":true,"default":""}]',
 '{search_software,list_clients}', 'system'),
('offene-alarme', 'Offene Alarme', 'Fasst offene Alarme zusammen und priorisiert sie, optional für einen Kunden.',
 E'Fasse die offenen Alarme zusammen. Kunde: "{{client}}" (leer = alle Kunden).\n1. Ist ein Kunde angegeben, löse ihn mit list_clients in eine client_id auf.\n2. list_alerts ohne erledigte Alarme, bei Bedarf mit client_id.\n3. Gruppiere nach Schweregrad und Ursache, fasse gleichartige Alarme zusammen und nenne zuerst, was sofort Aufmerksamkeit braucht (Fehler vor Warnungen, Server vor Arbeitsplätzen, Dauerbrenner markieren).\nErgebnis: höchstens zehn Punkte mit Gerät, Kunde und Empfehlung. Ändere nichts.',
 '[{"name":"client","description":"Kundenname (optional)","required":false,"default":""}]',
 '{list_clients,list_alerts,get_alert}', 'system'),
('ticket-zusammenfassen', 'Ticket zusammenfassen', 'Fasst Verlauf, Stand und nächste Schritte eines Tickets zusammen.',
 E'Lies Ticket {{ticket_id}} mit get_ticket.\nFasse zusammen: Anliegen in einem Satz, bisheriger Verlauf (wichtigste Kommentare mit Datum), aktueller Stand und Status, erfasste Zeit, verknüpftes Gerät (bei Bedarf get_agent) und konkrete nächste Schritte. Ändere nichts am Ticket.',
 '[{"name":"ticket_id","description":"Ticketnummer","required":true,"default":""}]',
 '{get_ticket,list_ticket_time_entries,get_agent}', 'system')
ON CONFLICT DO NOTHING;
