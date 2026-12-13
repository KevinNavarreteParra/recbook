-- The texts the cache has no vector for yet, each once however many works
-- share it: the descriptions in work_text, then the plots in work_plot
-- (internal/wiki). Texts of shelf works come first within each: they're
-- the seeds, so they matter most if a run is cut short. Descriptions come
-- before plots because every view but one depends on them.
WITH texts AS (
    SELECT work_id, text_hash, text, 0 AS kind FROM work_text
    UNION ALL
    SELECT work_id, text_hash, text, 1 FROM work_plot
)
SELECT t.text_hash, any_value(t.text) AS text
FROM texts t
JOIN work w USING (work_id)
WHERE t.text_hash NOT IN (SELECT text_hash FROM embedding WHERE model = $model)
GROUP BY t.text_hash
ORDER BY min(t.kind), bool_or(w.on_shelf) DESC, min(t.work_id)
