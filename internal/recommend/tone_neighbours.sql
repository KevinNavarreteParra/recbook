-- The borrowable works most like one seed in the tone view: those whose
-- tone (internal/tone) is nearest, by the distance between their axis
-- scores, scaled so 1 is the same tone and 0 the opposite on every axis.
-- Among works scored alike, those sharing more of the seed's moods come
-- first. A seed with no tone finds nothing.
WITH seed AS (
    SELECT * FROM work_tone WHERE work_id = $seed
)
SELECT
    b.work_id, b.title_id, b.title, b.author, b.narrator, b.duration_min, b.abridged,
    b.available, b.wait_days, b.holds, b.availability_at, b.url, s.tier,
    1 - sqrt(pow(tn.pace - seed.pace, 2) + pow(tn.weight - seed.weight, 2) + pow(tn.demand - seed.demand, 2)
           + pow(tn.style - seed.style, 2) + pow(tn.humor - seed.humor, 2) + pow(tn.violence - seed.violence, 2))
        / sqrt(24) AS similarity,
    tn.terms, tn.moods
FROM seed
CROSS JOIN work_tone tn
JOIN borrowable b ON b.work_id = tn.work_id
LEFT JOIN work_signal s ON s.work_id = b.work_id
WHERE NOT list_contains($exclude::BIGINT[], b.work_id)
  AND ($include_read OR NOT coalesce(s.finished, false))
  AND (b.available OR NOT $available_now)
  AND (b.available OR $max_wait < 0 OR b.wait_days <= $max_wait)
  AND (len($languages::VARCHAR[]) = 0 OR list_contains($languages::VARCHAR[], b.language))
  AND (len($tone::VARCHAR[]) = 0 OR coalesce(list_has_all(list_concat(tn.terms, tn.moods), $tone::VARCHAR[]), false))
  AND (NOT $classics OR b.work_id IN (SELECT work_id FROM work_plot WHERE $before = 0 OR first_year < $before))
ORDER BY similarity DESC, len(list_intersect(tn.moods, seed.moods)) DESC, hash(b.work_id)
LIMIT $k
