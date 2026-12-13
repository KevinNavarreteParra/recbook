-- The tone of each of the works in $ids that has one.
SELECT work_id, [pace, weight, demand, style, humor, violence] AS scores, terms, moods
FROM work_tone
WHERE list_contains($ids::BIGINT[], work_id)
