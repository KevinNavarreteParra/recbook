package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/KevinNavarreteParra/recbook/internal/hf"
	"github.com/KevinNavarreteParra/recbook/internal/store"
	"github.com/KevinNavarreteParra/recbook/internal/tone"
)

// toneTokenEnv names the Hugging Face token tone tags are paid with.
const toneTokenEnv = "RECBOOK_HF_TOKEN"

func newToneCmd(g *globals) *cobra.Command {
	var opts toneOptions
	cmd := &cobra.Command{
		Use:   "tone",
		Short: "Tag each work's tone with a language model, skipping any already tagged",
		Long: "Ask a language model on Hugging Face's inference router about each work's\n" +
			"tone: pace, weight, demand, style, humor, violence and moods (internal/tone).\n" +
			"Tags are cached by text, so a run only does what earlier runs didn't.\n" +
			"It's paid for with the Hugging Face token in $" + toneTokenEnv + ", at about\n" +
			"$7 for 100,000 books with the default model. Run `recbook build` first.\n\n" +
			"Tags by a model other than the default are kept, for comparing, but\n" +
			"results and filters use only the default's.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := g.openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer st.Close()
			if _, err := toneWorks(cmd.Context(), st, opts, cmd.OutOrStdout()); err != nil {
				return err
			}
			return st.Snapshot(cmd.Context(), g.servePath()) // so the web app sees the new tags
		},
	}
	cmd.Flags().StringVar(&opts.model, "model", tone.DefaultModel, "model on the router, org/name")
	cmd.Flags().StringVar(&opts.provider, "provider", tone.DefaultProvider, "who runs it; empty lets the router choose")
	cmd.Flags().IntVar(&opts.limit, "limit", 0, "stop after tagging this many new texts")
	cmd.Flags().IntVar(&opts.workers, "workers", 8, "requests in flight at once")
	return cmd
}

type toneOptions struct {
	model, provider string
	limit, workers  int
}

// toneWorks tags what isn't tagged yet. Without a token it says so and
// does nothing, since the nightly job runs it whether or not one is set.
func toneWorks(ctx context.Context, st *store.Store, opts toneOptions, out io.Writer) (tone.Report, error) {
	token := os.Getenv(toneTokenEnv)
	if token == "" {
		return tone.Report{}, fmt.Errorf("tone: no Hugging Face token: set %s", toneTokenEnv)
	}
	if opts.model == "" {
		opts.model, opts.provider = tone.DefaultModel, tone.DefaultProvider
	}
	tagger := tone.Router{Client: hf.NewClient(token), Model: opts.model, Provider: opts.provider}

	lastReport, lastDone := time.Now(), 0
	progress := func(done, total int) {
		elapsed := time.Since(lastReport)
		if elapsed < 30*time.Second {
			return
		}
		rate := float64(done-lastDone) / elapsed.Seconds()
		lastReport, lastDone = time.Now(), done
		left := time.Duration(float64(total-done)/rate) * time.Second
		fmt.Fprintf(out, "tone: %d of %d (%.1f/s, about %s left)\n", done, total, rate, left.Round(time.Minute))
	}

	rep, err := tone.Run(ctx, st, tagger, tone.Options{
		Model: opts.model, Provider: opts.provider, Limit: opts.limit, Workers: opts.workers, Progress: progress,
	})
	fmt.Fprintf(out, "tone: tagged %d texts with %s, %d left", rep.Tagged, opts.model, rep.Left)
	if rep.Failed > 0 {
		fmt.Fprintf(out, "; %d failed, to ask again next time", rep.Failed)
	}
	fmt.Fprintf(out, " (%d tokens read, %d written)\n", rep.InTokens, rep.OutTokens)
	if rep.Guessed > 0 {
		fmt.Fprintf(out, "tone: %d axes came without probabilities, so their scores are the level the model chose\n", rep.Guessed)
	}
	if rep.Stopped != nil {
		fmt.Fprintln(out, "tone: stopped early:", rep.Stopped)
	}
	return rep, err
}

// toneFlag is a --tone flag: the terms a result's tone must have. Given
// more than once, it wants all of them.
type toneFlag struct{ terms *[]string }

func (f toneFlag) String() string {
	if f.terms == nil {
		return ""
	}
	return strings.Join(*f.terms, ",")
}

func (f toneFlag) Set(s string) error {
	terms, err := tone.ParseTerms(strings.Join(append(*f.terms, s), ","))
	if err != nil {
		return err
	}
	*f.terms = terms
	return nil
}

func (f toneFlag) Type() string { return "terms" }

// addToneFlag adds --tone, which fills terms.
func addToneFlag(fs *pflag.FlagSet, terms *[]string) {
	fs.Var(toneFlag{terms}, "tone", "only books whose tone has all these terms, comma-separated (needs recbook tone): "+
		strings.Join(tone.Terms(), ", "))
}
