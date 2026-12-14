package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/KevinNavarreteParra/recbook/internal/atlas"
	"github.com/KevinNavarreteParra/recbook/internal/embed"
)

func newMapCmd(g *globals) *cobra.Command {
	var books bool
	cmd := &cobra.Command{
		Use:   "map",
		Short: "List the neighbourhoods of the books I've finished, as the web app's map draws them",
		Long: "Group the books I've finished into neighbourhoods of books whose descriptions\n" +
			"read alike, and list each one: its name, how many books I finished in it each\n" +
			"year, and how many backlog books the library has near it. This is the web\n" +
			"app's Explore page in text. Run `recbook build` and `recbook embed` first.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := g.openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer st.Close()
			m, err := atlas.Load(cmd.Context(), st, embed.DefaultModel)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			last := time.Now().Year()
			first := last - 5
			fmt.Fprintf(out, "%d finished books in %d neighbourhoods; %d between them\n\n",
				m.Finished(), len(m.Hoods), m.Between)
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			header := []string{"neighbourhood", "finished"}
			for y := first; y <= last; y++ {
				header = append(header, fmt.Sprint(y))
			}
			header = append(header, "backlog", "free now")
			fmt.Fprintln(tw, strings.Join(header, "\t"))
			for h, hood := range m.Hoods {
				free := 0
				for _, i := range hood.Backlog {
					if m.Books[i].Available {
						free++
					}
				}
				row := []string{hood.Name, fmt.Sprint(len(hood.Finished))}
				for _, n := range m.Years(h, first, last) {
					row = append(row, fmt.Sprint(n))
				}
				row = append(row, fmt.Sprint(len(hood.Backlog)), fmt.Sprint(free))
				fmt.Fprintln(tw, strings.Join(row, "\t"))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			if !books {
				return nil
			}
			for _, hood := range m.Hoods {
				fmt.Fprintf(out, "\n%s (%s)\n", hood.Name, strings.Join(hood.Subjects, "; "))
				for _, i := range hood.Finished {
					fmt.Fprintf(out, "  %s · %s\n", m.Books[i].Title, m.Books[i].Author)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&books, "books", false, "also list each neighbourhood's finished books")
	return cmd
}
