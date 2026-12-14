-- The genre view's features (subjects, internal/recommend's genre.sql) of
-- the books I've finished, for naming the neighbourhoods they fall into.
SELECT g.work_id, g.feature
FROM genre_vector g
JOIN work_signal s USING (work_id)
WHERE s.finished
