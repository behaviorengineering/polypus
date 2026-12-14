package phoenix

// Span filterCondition strings accepted by Phoenix validateSpanFilterCondition.
const (
	FilterClientGETInName            = "'CLIENT GET' in name"
	FilterPolypusChatInName          = "'polypus.chat' in name"
	FilterPolypusRouterInName        = "'polypus.router' in name"
	FilterPolypusBatchInName         = "'polypus.batch' in name"
	FilterPolypusSpeechInName        = "'polypus.speech' in name"
	FilterPolypusTranscriptionInName = "'polypus.transcription' in name"
	FilterPolypusEmbeddingsInName    = "'polypus.embeddings' in name"
	FilterPolypusSystemOneInName     = "'polypus.systemone' in name"
	FilterSpanKindTOOL               = "span_kind == 'TOOL'"
	FilterSpanKindTOOLError          = "span_kind == 'TOOL' and status_code == 'ERROR'"
	FilterInterventionPresent        = "attributes['polypus.intervention'] != ''"
	FilterStreamSSEDrop              = "attributes['polypus.stream.sse_action'] == 'drop'"
	FilterHTTP429                    = "attributes['polypus.failure.http_status'] == 429"
	FilterHTTP503                    = "attributes['polypus.failure.http_status'] == 503"
)
