-- The books nearest a vector in the content view: the books I've finished
-- (if $finished), and the unfinished ones the library has in my languages
-- (if $borrowable; only those it can lend now, if $available_now), best
-- first. Vectors are unit length, so the inner product is the cosine.
-- The candidates come first, so only their vectors are compared.
WITH candidate AS (
    SELECT work_id FROM work_signal WHERE $finished AND finished
    UNION
    SELECT b.work_id
    FROM borrowable b
    LEFT JOIN work_signal s USING (work_id)
    WHERE $borrowable AND NOT coalesce(s.finished, false)
      AND (len($languages::VARCHAR[]) = 0 OR list_contains($languages::VARCHAR[], b.language))
      AND (b.available OR NOT $available_now)
),
near AS (
    SELECT v.work_id, list_inner_product(v.vector, $vector::FLOAT[]) AS similarity
    FROM candidate c
    JOIN work_vector v ON v.work_id = c.work_id AND v.model = $model
    WHERE NOT list_contains($exclude::BIGINT[], v.work_id)
    ORDER BY similarity DESC, v.work_id
    LIMIT $k
)
SELECT
    n.work_id,
    w.title,
    coalesce(w.author, '') AS author,
    coalesce(s.finished, false) AS finished,
    coalesce(s.tier IN ('T4', 'T5'), false) AND NOT coalesce(s.finished, false) AS backlog,
    b.work_id IS NOT NULL AS borrowable,
    coalesce(b.available, false) AS available,
    b.wait_days,
    n.similarity
FROM near n
JOIN work w USING (work_id)
LEFT JOIN work_signal s USING (work_id)
LEFT JOIN borrowable b USING (work_id)
ORDER BY n.similarity DESC, n.work_id
