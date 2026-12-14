-- The books I finished most recently, newest first, for "Like ..." on the
-- Tonight page: only those with a description or subjects to compare.
SELECT w.work_id, w.title, coalesce(w.author, ''), max(h.happened_on) AS finished_on
FROM history h
JOIN work w USING (work_id)
WHERE h.kind = 'finished' AND h.happened_on IS NOT NULL
  AND (w.work_id IN (SELECT work_id FROM work_vector WHERE model = $model)
       OR w.work_id IN (SELECT work_id FROM genre_vector))
GROUP BY ALL
ORDER BY finished_on DESC, w.work_id
LIMIT $limit
