package citations

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"rk-agent/internal/papers"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	ToolName      = "export_bibtex"
	BatchToolName = "export_bibtex_batch"
	BatchLimit    = 8
)

type batchArgs struct {
	Records []papers.Citation `json:"records"`
}

type Artifact struct {
	Filename string `json:"filename"`
	Content  string `json:"content"`
}

func newServer() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "rk-citations", Version: "1.0.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: ToolName, Description: "将已核对的论文元数据转换为 BibTeX"}, formatCitation)
	mcp.AddTool(server, &mcp.Tool{Name: BatchToolName, Description: "将最多八篇已核对的论文合并为一份 BibTeX"}, formatBatch)
	return server
}

// Serve exposes the same tool over standard input and output to MCP clients.
func Serve(ctx context.Context) error {
	return newServer().Run(ctx, &mcp.StdioTransport{})
}

// Generate invokes the registered tool through an MCP session without a network listener.
func Generate(ctx context.Context, record papers.Citation) (Artifact, error) {
	return GenerateBatch(ctx, []papers.Citation{record})
}

// GenerateBatch uses one MCP call and returns one BibTeX file.
func GenerateBatch(ctx context.Context, records []papers.Citation) (Artifact, error) {
	if len(records) == 0 || len(records) > BatchLimit {
		return Artifact{}, errors.New("引文数量超出支持范围")
	}
	name, filename := BatchToolName, "references.bib"
	var arguments any = batchArgs{Records: records}
	if len(records) == 1 {
		name, filename, arguments = ToolName, "reference.bib", records[0]
	}
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := newServer().Connect(ctx, serverTransport, nil)
	if err != nil {
		return Artifact{}, err
	}
	defer serverSession.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "rk-agent", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		return Artifact{}, err
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		return Artifact{}, err
	}
	if result.IsError || len(result.Content) != 1 {
		return Artifact{}, errors.New("MCP 引文工具未返回可用结果")
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok || strings.TrimSpace(text.Text) == "" {
		return Artifact{}, errors.New("MCP 引文工具返回空文件")
	}
	return Artifact{Filename: filename, Content: text.Text}, nil
}

var bibEscape = strings.NewReplacer(
	`\`, `\textbackslash{}`, "{", `\{`, "}", `\}`, "#", `\#`, "$", `\$`,
	"%", `\%`, "&", `\&`, "_", `\_`, "^", `\textasciicircum{}`, "~", `\textasciitilde{}`,
)

func formatCitation(ctx context.Context, req *mcp.CallToolRequest, record papers.Citation) (*mcp.CallToolResult, any, error) {
	return formatBatch(ctx, req, batchArgs{Records: []papers.Citation{record}})
}

func formatBatch(_ context.Context, _ *mcp.CallToolRequest, input batchArgs) (*mcp.CallToolResult, any, error) {
	if len(input.Records) == 0 || len(input.Records) > BatchLimit {
		return nil, nil, errors.New("引文数量超出支持范围")
	}
	seen := make(map[string]bool)
	keys := make(map[string]bool)
	var entries []string
	for _, record := range input.Records {
		doi := strings.ToLower(papers.NormalizeDOI(record.DOI))
		if doi == "" || strings.TrimSpace(record.Title) == "" {
			return nil, nil, errors.New("生成 BibTeX 需要有效 DOI 和题名")
		}
		if seen[doi] {
			continue
		}
		seen[doi] = true
		key := "doi-" + strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				return r
			}
			return '-'
		}, doi)
		if keys[key] {
			key = "doi:x" + hex.EncodeToString([]byte(doi))
		}
		keys[key] = true
		entries = append(entries, formatEntry(record, key))
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Join(entries, "\n")}}}, nil, nil
}

func formatEntry(record papers.Citation, key string) string {
	kind := "misc"
	if record.Type == "journal-article" && record.Journal != "" {
		kind = "article"
	}
	var bib strings.Builder
	fmt.Fprintf(&bib, "@%s{%s,\n", kind, key)
	field := func(name, value string) {
		if value = strings.Join(strings.Fields(value), " "); value != "" {
			fmt.Fprintf(&bib, "  %s = {%s},\n", name, bibEscape.Replace(value))
		}
	}
	field("title", record.Title)
	field("author", strings.Join(record.Authors, " and "))
	if record.Year > 0 {
		field("year", strconv.Itoa(record.Year))
	}
	field("journal", record.Journal)
	field("volume", record.Volume)
	field("number", record.Issue)
	field("pages", record.Pages)
	field("doi", papers.NormalizeDOI(record.DOI))
	bib.WriteString("}\n")
	return bib.String()
}
