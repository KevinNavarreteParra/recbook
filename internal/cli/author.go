package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/KevinNavarreteParra/recbook/internal/authors"
	"github.com/KevinNavarreteParra/recbook/internal/store"
)

// authorQuery is what an `author` command line asks for; like
// similarQuery, the query suite runs saved ones too.
type authorQuery struct {
	opts authors.Options
}

func (q *authorQuery) flags(fs *pflag.FlagSet) {
	fs.BoolVar(&q.opts.AvailableNow, "available-now", false, "only titles borrowable right now")
	fs.IntVar(&q.opts.MaxWaitDays, "max-wait", -1, "only titles available within this many days")
	fs.BoolVar(&q.opts.IncludeRead, "include-read", false, "also show books I've finished")
	fs.IntVar(&q.opts.Authors, "authors", 10, "how many similar authors")
	fs.IntVar(&q.opts.PerAuthor, "books", 3, "books shown for each similar author")
	fs.IntVar(&q.opts.MinWorks, "min-works", authors.DefaultMinWorks, "embedded books a similar author needs")
	fs.Float64Var(&q.opts.SubjectWeight, "subject-weight", authors.DefaultSubjectWeight,
		"how much being shelved alike counts in ranking similar authors, against reading alike's 1 (0: content alone)")
	fs.IntVar(&q.opts.Limit, "limit", 50, "show at most this many of the author's own books")
}

// run finds the author by name and looks them up. It also returns the
// other authors the name matched.
func (q *authorQuery) run(ctx context.Context, st *store.Store, name string, languages []string) (*authors.Result, []authors.Author, error) {
	found, err := authors.Find(ctx, st, name)
	if err != nil {
		return nil, nil, err
	}
	if len(found) == 0 {
		return nil, nil, fmt.Errorf("no author matches %q; try their surname alone", name)
	}
	q.opts.Languages = languages
	if q.opts.SubjectWeight == 0 {
		q.opts.SubjectWeight = -1 // Lookup's word for none; its 0 is the default
	}
	res, err := authors.Lookup(ctx, st, found[0].ID, q.opts)
	return res, found[1:], err
}

func newAuthorCmd(g *globals) *cobra.Command {
	var q authorQuery
	cmd := &cobra.Command{
		Use:   "author <name>",
		Short: "More by an author, and the authors most like them",
		Long: "Show an author's books the library can lend that I haven't finished, most\n" +
			"borrowable first, and the authors whose books read most like theirs and are\n" +
			"shelved most like theirs (--subject-weight), each with the few of their books\n" +
			"nearest the author's. Name the author by a few words of their name; authors\n" +
			"I've read are matched first. Similar authors need --min-works embedded\n" +
			"books, since one or two say little about an author. Needs `recbook build`\n" +
			"and `recbook embed`.",
		Example: `  recbook author le carre
  recbook author feynman --available-now --authors 5`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := g.openStore(ctx)
			if err != nil {
				return err
			}
			defer st.Close()

			res, others, err := q.run(ctx, st, strings.Join(args, " "), g.languages())
			if err != nil {
				return err
			}
			printAuthor(cmd.OutOrStdout(), res, others)
			return nil
		},
	}
	q.flags(cmd.Flags())
	return cmd
}

// printAuthor writes the author, the two sections, and any other authors
// the name matched.
func printAuthor(out io.Writer, res *authors.Result, others []authors.Author) {
	a := res.Author
	fmt.Fprintf(out, "%s: %s\n", a.Name, a.Counts())
	if len(others) > 0 {
		var names []string
		for _, o := range others {
			names = append(names, o.Name)
		}
		fmt.Fprintf(out, "also matched: %s\n", strings.Join(names, ", "))
	}
	for _, s := range res.Spellings {
		fmt.Fprintf(out, "maybe also credited as %s (%s): try `recbook author %s`\n",
			s.Name, plural(int64(s.InCatalog), "book"), s.ID)
	}

	fmt.Fprintf(out, "\nMore by %s\n", a.Name)
	if len(res.More) == 0 {
		fmt.Fprintln(out, "  nothing else of theirs to borrow")
	} else {
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  title\tnarrator\tlength\tavailability\tmine\tlink")
		for _, b := range res.More {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\n", b.Title, b.Narrator, hoursMinutes(b.DurationMin, b.Abridged),
				availabilityText(b.Available, b.WaitDays, b.Holds, b.AsOf), mine(b.Tier), b.URL)
		}
		tw.Flush()
	}

	fmt.Fprintln(out, "\nSimilar authors")
	switch {
	case res.Embedded == 0:
		fmt.Fprintln(out, "  none of their books has been embedded yet")
		return
	case len(res.Similar) == 0:
		fmt.Fprintln(out, "  none with books that match the filters")
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "    title\tlength\tavailability\tmine\tsimilarity\tlink")
	for _, n := range res.Similar {
		read := ""
		if n.Finished > 0 {
			read = fmt.Sprintf(", %d finished", n.Finished)
		}
		for _, s := range n.Spellings {
			read += "; maybe also credited as " + s.Name
		}
		// No tab, so the author's line doesn't widen the title column.
		fmt.Fprintf(tw, "  %s (%s; %s%s)\n", n.Name, n.SimilarityText(), plural(int64(n.Embedded), "book"), read)
		for _, b := range n.Books {
			fmt.Fprintf(tw, "    %s\t%s\t%s\t%s\t%.2f\t%s\n", b.Title, hoursMinutes(b.DurationMin, b.Abridged),
				availabilityText(b.Available, b.WaitDays, b.Holds, b.AsOf), mine(b.Tier), b.Similarity, b.URL)
		}
	}
	tw.Flush()
}
