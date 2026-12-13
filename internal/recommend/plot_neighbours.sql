-- The borrowable works most like one seed in the plot view: the cosine of
-- their Wikipedia plots' or summaries' vectors (internal/wiki), as the
-- content view compares descriptions. Only works with a plot can be found.
SELECT
    b.work_id, b.title_id, b.title, b.author, b.narrator, b.duration_min, b.abridged,
    b.available, b.wait_days, b.holds, b.availability_at, b.url, s.tier,
    list_inner_product(v.vector, $seed::FLOAT[]) AS similarity,
    tn.terms, tn.moods
FROM borrowable b
JOIN plot_vector v ON v.model = $model AND v.work_id = b.work_id
LEFT JOIN work_signal s ON s.work_id = b.work_id
LEFT JOIN work_tone tn ON tn.work_id = b.work_id
WHERE NOT list_contains($exclude::BIGINT[], b.work_id)
  AND ($include_read OR NOT coalesce(s.finished, false))
  AND (b.available OR NOT $available_now)
  AND (b.available OR $max_wait < 0 OR b.wait_days <= $max_wait)
  AND (len($languages::VARCHAR[]) = 0 OR list_contains($languages::VARCHAR[], b.language))
  AND (len($tone::VARCHAR[]) = 0 OR coalesce(list_has_all(list_concat(tn.terms, tn.moods), $tone::VARCHAR[]), false))
  AND (NOT $classics OR b.work_id IN (SELECT work_id FROM work_plot WHERE $before = 0 OR first_year < $before))
ORDER BY similarity DESC
LIMIT $k
