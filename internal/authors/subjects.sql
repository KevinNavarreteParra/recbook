-- author_genre: each author's subject profile (spec §6), the genre view of
-- their works taken together: the sum of their works' genre vectors
-- (recommend's genre.sql), scaled to unit length. Each work's vector has
-- unit length, so every book counts alike however many headings it has,
-- and the headings most of their books share weigh most. As in a work's
-- vector, the sum of two authors' weights multiplied over the features
-- they share is their cosine.
--
-- It tells apart authors whose blurbs read alike but who are shelved
-- differently: content alone puts Adrian Goldsworthy and Anthony Everitt,
-- historians of Rome, among Robert Harris's nearest, and his novels about
-- Rome are shelved as historical fiction.
CREATE OR REPLACE TABLE author_genre AS
WITH summed AS (
    SELECT aw.author_id, g.feature, sum(g.weight) AS weight
    FROM author_work aw
    JOIN genre_vector g USING (work_id)
    GROUP BY aw.author_id, g.feature
)
SELECT author_id, feature, weight / sqrt(sum(weight * weight) OVER (PARTITION BY author_id)) AS weight
FROM summed;
