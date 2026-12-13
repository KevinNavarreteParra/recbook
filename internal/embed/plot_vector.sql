-- plot_vector: each work's plot vector, per model: its text in work_plot
-- (internal/wiki), looked up in the embedding cache, as work_vector is for
-- descriptions.
CREATE OR REPLACE TABLE plot_vector AS
SELECT p.work_id, e.model, e.vector
FROM work_plot p
JOIN embedding e USING (text_hash)
ORDER BY e.model, p.work_id;
