package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Descriptions shaped like the ones the integrations write today.
const (
	reviewTodo = `<p>TODO del video Undertale · Pacifist</p><p>Scadenza esplicita: 11/01 (scritta nel TODO).</p>` +
		`<p>Apri: <a href="https://review.example/">https://review.example/</a></p>` +
		`<p><small>ID Review Server: review-server:todo:6546cf280484435fb8e9ae018fd3273c</small></p>`
	reviewShort = `<p>Arrivati dalla revisione notturna.</p><p>Apri: <a href="https://review.example/#short">https://review.example/#short</a></p>` +
		`<p><em>Si chiude da sola quando nel Cruscotto non ci sono più short da vedere.</em></p>` +
		`<p><small>ID Review Server: review-server:short:da-vedere</small></p>`
	reviewDerived = `<p>Il Cruscotto segnala un problema.</p><p>Scadenza derivata: 18/12 = il giorno prima dell&#x27;uscita.</p>` +
		`<p><small>ID Review Server: review-server:problemi:eccezione:2026-12-19:fuori-slot:ab4fff36</small></p>`
	anytypeTask = `<p>Verifica degli identificativi social.</p><p>AnyType: Testare · priorità Alta</p>` +
		`<p>Apri: <a href="anytype://object?objectId=bafyreicpwco7y37zuuaq2stylnnugwcmtr26gkk3mecrz6rzdooarmd6ja&amp;spaceId=bafyreibb.1qls">anytype://object?objectId=bafyreicpwco7y37zuuaq2stylnnugwcmtr26gkk3mecrz6rzdooarmd6ja&amp;spaceId=bafyreibb.1qls</a></p>` +
		`<p><small>ID AnyType: anytype:task:bafyreicpwco7y37zuuaq2stylnnugwcmtr26gkk3mecrz6rzdooarmd6ja</small></p>`
	invoices = "Lavoro in corso da portare a termine.\n--- My-Invoices ---\n" +
		"La spunta completa tutte le attività aperte (8) del progetto #198, lasciando aperto il progetto.\n" +
		"https://my-invoices.example/admin/projects/view/198\n" +
		"my-invoices:project:198 · ref:5efb33b3229cca328bcc5a92"
	anytypeList = `<p>Le prossime 5:</p><p>• FE · Chi eri <a href="anytype://object?objectId=bafyreibk34fmn2uy6bgckt7dmnqrmdgee3otyk3bc6d7jaffrcshoduxdi&amp;spaceId=x.1">anytype://object?objectId=bafyreibk34fmn2uy6bgckt7dmnqrmdgee3otyk3bc6d7jaffrcshoduxdi&amp;spaceId=x.1</a></p>`
)

func TestParseLegacyMetadata(t *testing.T) {
	t.Run("Review Server todo with an explicit due date", func(t *testing.T) {
		got := ParseLegacyMetadata(reviewTodo)
		require.Equal(t, &ChoreSource{
			System: "review-server", ExternalID: "todo:6546cf280484435fb8e9ae018fd3273c", URL: "https://review.example/",
		}, got.Source)
		require.Equal(t, "explicit", got.DueOrigin)
		require.Equal(t, "11/01 (scritta nel TODO).", got.DueReason)
		require.Len(t, got.Evidence, 2)
	})

	t.Run("a task that closes itself is source_verified", func(t *testing.T) {
		got := ParseLegacyMetadata(reviewShort)
		require.Equal(t, "short:da-vedere", got.Source.ExternalID)
		require.Equal(t, "https://review.example/#short", got.Source.URL)
		require.Equal(t, "source_verified", got.Source.CompletionMode)
		require.Empty(t, got.DueOrigin)
	})

	t.Run("a derived due date keeps its reason, entities decoded", func(t *testing.T) {
		got := ParseLegacyMetadata(reviewDerived)
		require.Equal(t, "derived", got.DueOrigin)
		require.Equal(t, "18/12 = il giorno prima dell'uscita.", got.DueReason)
		require.Equal(t, "problemi:eccezione:2026-12-19:fuori-slot:ab4fff36", got.Source.ExternalID)
		require.Empty(t, got.Source.URL, "no link in the description")
	})

	t.Run("AnyType task with its deep link", func(t *testing.T) {
		got := ParseLegacyMetadata(anytypeTask)
		require.Equal(t, "anytype", got.Source.System)
		require.Equal(t, "task:bafyreicpwco7y37zuuaq2stylnnugwcmtr26gkk3mecrz6rzdooarmd6ja", got.Source.ExternalID)
		require.Equal(t, "anytype://object?objectId=bafyreicpwco7y37zuuaq2stylnnugwcmtr26gkk3mecrz6rzdooarmd6ja&spaceId=bafyreibb.1qls", got.Source.URL)
		require.Empty(t, got.Source.CompletionMode)
	})

	t.Run("My-Invoices plain text", func(t *testing.T) {
		got := ParseLegacyMetadata(invoices)
		require.Equal(t, &ChoreSource{
			System: "my-invoices", ExternalID: "project:198",
			URL: "https://my-invoices.example/admin/projects/view/198", CompletionMode: "bidirectional",
		}, got.Source)
	})

	t.Run("My-Invoices renewal review keeps its full id", func(t *testing.T) {
		got := ParseLegacyMetadata("Controllare le unioni nelle Segnalazioni. La spunta archivia gli avvisi esaminati senza modificare le fatture.\n" +
			"https://my-invoices.example/admin/renewals/service/1?tab=flags\n" +
			"my-invoices:renewal:1:review · ref:0b18a968a0db78cb8e39b328")
		require.Equal(t, &ChoreSource{
			System: "my-invoices", ExternalID: "renewal:1:review",
			URL: "https://my-invoices.example/admin/renewals/service/1?tab=flags", CompletionMode: "bidirectional",
		}, got.Source)
	})

	t.Run("Review Server activity opens the page of its Apri line", func(t *testing.T) {
		got := ParseLegacyMetadata(`<p>Silksong · fase Montaggio</p><p>Scadenza ufficiale: 06/01 (dal piano di uscita).</p>` +
			`<p>Se la completi su Donetick si chiude solo se il gate del video è passato.</p>` +
			`<p>Apri: <a href="https://app.notion.example/p/E05-42c6">https://app.notion.example/p/E05-42c6</a></p>` +
			`<p><small>ID Review Server: review-server:attivita:42c6c96e-edf3-812c</small></p>`)
		require.Equal(t, &ChoreSource{
			System: "review-server", ExternalID: "attivita:42c6c96e-edf3-812c",
			URL: "https://app.notion.example/p/E05-42c6", CompletionMode: "source_verified",
		}, got.Source)
		require.Equal(t, "explicit", got.DueOrigin)
		require.Equal(t, "06/01 (dal piano di uscita).", got.DueReason)
	})

	t.Run("links alone are not a source", func(t *testing.T) {
		require.True(t, ParseLegacyMetadata(anytypeList).IsEmpty())
		require.True(t, ParseLegacyMetadata("<p>Dopo la conclusione di Ocarina of Time.</p>").IsEmpty())
		require.True(t, ParseLegacyMetadata("").IsEmpty())
	})

	t.Run("merge fills only empty fields", func(t *testing.T) {
		legacy := ParseLegacyMetadata(reviewTodo)
		current := ChoreMetadata{DueOrigin: ptr("manual")}
		next, changed := MergeLegacy(current, legacy, true)
		require.True(t, changed)
		require.Equal(t, "review-server", *next.SourceSystem)
		require.Equal(t, "manual", *next.DueOrigin, "a value already set wins")
		require.Nil(t, next.DueReason)
		require.NoError(t, next.Validate())

		same, changed := MergeLegacy(next, legacy, true)
		require.False(t, changed, "running it again changes nothing")
		require.Equal(t, next, same)

		withoutSource, changed := MergeLegacy(ChoreMetadata{}, legacy, false)
		require.True(t, changed)
		require.Nil(t, withoutSource.SourceSystem)
		require.Equal(t, "explicit", *withoutSource.DueOrigin)
	})
}
