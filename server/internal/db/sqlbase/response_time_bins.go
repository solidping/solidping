package sqlbase

// P50Rank is models.ResponseTimeBinP50Index's 0-based index (n / 2) as a 1-based
// ROW_NUMBER, integer division in both engines.
const P50Rank = "ranked.rn = ranked.cnt / 2 + 1"
