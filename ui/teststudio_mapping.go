package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/saturn-ai-666/saturn-superman/internal/gateway"
	"github.com/saturn-ai-666/saturn-superman/internal/screen"
	"github.com/saturn-ai-666/saturn-superman/internal/teststudio"
)

// testStudioMappingState is transient UI state. The saved project contains
// only the reusable binding, never the value observed during recording.
type testStudioMappingState struct {
	selectedRequest     string
	requestFilter       string
	responseFieldFilter string
	selectedElement     string
	name                string
	jsonPath            string
	extract             string
	rule                string
	transform           string
}

func (a *app) mappingStateFor(id string) *testStudioMappingState {
	a.studioMappingInit()
	s := a.mappingState[id]
	if s.extract == "" {
		s.extract = "label"
	}
	if s.rule == "" {
		s.rule = "api_value_equals_screen_value"
	}
	a.mappingState[id] = s
	return &s
}

func (a *app) studioMappingInit() {
	if a.mappingState == nil {
		a.mappingState = map[string]testStudioMappingState{}
	}
	if a.controlTrees == nil {
		a.controlTrees = map[string]*screen.Screen{}
	}
	if a.controlTreeBusy == nil {
		a.controlTreeBusy = map[string]bool{}
	}
	if a.controlTreeRequested == nil {
		a.controlTreeRequested = map[string]bool{}
	}
	if a.controlTreeErr == nil {
		a.controlTreeErr = map[string]string{}
	}
}

func (a *app) requestControlTree(id string) {
	a.studioMappingInit()
	if id == "" || a.controlTreeBusy[id] {
		return
	}
	observer, ok := a.api.(testStudioObserver)
	if !ok {
		a.controlTreeErr[id] = "当前网关不支持控件树读取"
		return
	}
	a.controlTreeRequested[id] = true
	a.controlTreeBusy[id] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		tree, err := observer.TestStudioObserve(ctx, id)
		a.post(func() {
			a.controlTreeBusy[id] = false
			if err != nil {
				a.controlTreeErr[id] = err.Error()
				return
			}
			a.controlTreeErr[id] = ""
			a.controlTrees[id] = tree
		})
	}()
}

func mappingLocator(e screen.Element) string {
	switch {
	case e.ID != "":
		return "id=" + e.ID
	case e.Label != "":
		return "label=" + e.Label
	case e.Hint != "":
		return "hint=" + e.Hint
	case e.Path != "":
		return "path=" + e.Path
	default:
		return ""
	}
}

func mappingElementLabel(e screen.Element) string {
	label := firstNonEmptyText(e.ID, e.Label, e.Hint, e.Path, "未命名控件")
	if e.Role != "" {
		label = e.Role + " · " + label
	}
	return label
}

func (a *app) selectMappingRequest(id string, row gateway.TestStudioTraffic) {
	s := a.mappingStateFor(id)
	s.selectedRequest = row.ID
	if s.name == "" {
		s.name = firstNonEmptyText(row.StepText, row.Method+" "+row.Host, "接口与页面字段一致性")
	}
	a.mappingState[id] = *s
}

func (a *app) selectMappingElement(id string, e screen.Element) {
	s := a.mappingStateFor(id)
	s.selectedElement = mappingLocator(e)
	if number := firstScreenNumber(firstNonEmptyText(e.Content, e.Label)); strings.Contains(number, ".") {
		s.extract = "number"
	}
	if s.name == "" {
		s.name = firstNonEmptyText(e.Label, e.ID, "接口与页面字段一致性")
	}
	a.mappingState[id] = *s
}

func (a *app) saveFieldMapping(id string, rows []gateway.TestStudioTraffic, tree *screen.Screen) {
	s := a.mappingStateFor(id)
	var row *gateway.TestStudioTraffic
	for i := range rows {
		if rows[i].ID == s.selectedRequest {
			row = &rows[i]
			break
		}
	}
	var element *screen.Element
	if tree != nil {
		for i := range tree.Elements {
			if mappingLocator(tree.Elements[i]) == s.selectedElement {
				element = &tree.Elements[i]
				break
			}
		}
	}
	if row == nil || element == nil || strings.TrimSpace(s.jsonPath) == "" {
		a.studio.status = "请先选择接口请求、控件，并填写响应 JSONPath"
		return
	}
	u, _ := url.Parse(row.URL)
	path := u.Path
	if path == "" {
		path = row.URL
	}
	mapping := teststudio.FieldMapping{
		ID:        fmt.Sprintf("mapping-%d", time.Now().UnixNano()),
		Name:      firstNonEmptyText(strings.TrimSpace(s.name), "接口与页面字段一致性"),
		Request:   teststudio.NetworkRequestMatch{Method: row.Method, Host: firstNonEmptyText(row.Host, u.Host), Path: path},
		Response:  teststudio.NetworkResponseMatch{JSONPath: strings.TrimSpace(s.jsonPath)},
		Screen:    teststudio.ScreenValueMatch{Locator: s.selectedElement, Extract: firstNonEmptyText(s.extract, "label")},
		Rule:      firstNonEmptyText(s.rule, "api_value_equals_screen_value"),
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if strings.TrimSpace(s.transform) != "" {
		mapping.Transform = map[string]string{"expression": strings.TrimSpace(s.transform)}
	}
	a.studio.project.Mappings = append(a.studio.project.Mappings, mapping)
	if err := teststudio.Save(a.studio.path, a.studio.project); err != nil {
		a.studio.status = "保存字段映射失败：" + err.Error()
		return
	}
	a.studio.status = "已保存接口字段与 UI 控件映射，可用于后续回归测试"
}

func (a *app) deleteFieldMapping(index int) {
	if index < 0 || index >= len(a.studio.project.Mappings) {
		return
	}
	a.studio.project.Mappings = append(a.studio.project.Mappings[:index], a.studio.project.Mappings[index+1:]...)
	if err := teststudio.Save(a.studio.path, a.studio.project); err != nil {
		a.studio.status = "删除字段映射失败：" + err.Error()
		return
	}
	a.studio.status = "已删除字段映射"
}

// controlTreePanel is intentionally shown when the HTTP panel is closed: the
// right column then becomes a useful live inspector instead of empty space.
func (a *app) controlTreePanel(c *mg.Context, d gateway.DeviceView, p *palette) {
	id := d.Info.ID
	a.studioMappingInit()
	if !a.controlTreeRequested[id] {
		a.requestControlTree(id)
	}
	tree := a.controlTrees[id]
	mg.Column(c.Key("control-tree-" + id)).Gap(6).Children(func() {
		mg.Row(c).AlignItems(mg.Center).Gap(6).Children(func() {
			mg.Text(c, "控件树").FontWeight(fwMedium)
			mg.Text(c, "手动绑定 UI 字段").FontSize(fsCaption).TextColor(p.ink3)
			mg.Spacer(c)
			if button(c, "刷新", btnOpt{small: true, icon: icRotate}).Clicked() {
				a.requestControlTree(id)
			}
		})
		if a.controlTreeBusy[id] {
			mg.Text(c, "正在读取控件树…").FontSize(fsCaption).TextColor(p.ink2)
			return
		}
		if errText := a.controlTreeErr[id]; errText != "" {
			mg.Text(c, "控件树读取失败："+errText).FontSize(fsCaption).TextColor(p.red).LineHeight(1.25)
		}
		if tree == nil || len(tree.Elements) == 0 {
			mg.Text(c, "暂无控件树。点击刷新，或先在手机上打开目标页面。").FontSize(fsCaption).TextColor(p.ink3).LineHeight(1.25)
			return
		}
		mg.Text(c, fmt.Sprintf("%s · %d 个控件", firstNonEmptyText(tree.App.Name, tree.App.ID, "当前页面"), len(tree.Elements))).FontSize(fsCaption).TextColor(p.ink2)
		mg.Scroll(c.Key("control-tree-list-" + id)).MaxHeight(300).Gap(4).Children(func() {
			for _, element := range tree.Elements {
				e := element
				row := mg.ButtonBase(c.Key(fmt.Sprintf("control-tree-element-%s-%d", id, e.Ref))).Padding(6, 8).Radius(rSmall).AlignItems(mg.Start).Justify(mg.Start).FillWidth().Label("选择控件 " + mappingElementLabel(e))
				if a.mappingStateFor(id).selectedElement == mappingLocator(e) {
					row.Background(p.accentTint)
				}
				if row.Clicked() {
					a.selectMappingElement(id, e)
				}
				row.Children(func() {
					mg.Column(c).Gap(1).Children(func() {
						mg.Text(c, mappingElementLabel(e)).FontSize(fsCaption).TextColor(p.ink2).SingleLine()
						meta := []string{e.Path}
						if e.Content != "" {
							meta = append(meta, "value="+e.Content)
						}
						mg.Text(c, strings.Join(nonEmptyStrings(meta), " · ")).FontSize(10).TextColor(p.ink3).SingleLine()
					})
				})
			}
		})
	})
}

func nonEmptyStrings(values []string) []string {
	out := values[:0]
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			out = append(out, value)
		}
	}
	return out
}

func (a *app) fieldMappingPanel(c *mg.Context, d gateway.DeviceView, rows []gateway.TestStudioTraffic, p *palette) {
	id := d.Info.ID
	s := a.mappingStateFor(id)
	tree := a.controlTrees[id]
	if tree == nil && !a.controlTreeBusy[id] {
		a.requestControlTree(id)
	}
	if reader, ok := a.api.(testStudioTrafficDisplayReader); ok {
		// The traffic list may have been loaded without bodies for speed. Field
		// mapping always needs the local raw response, so reload the bounded
		// bodies here instead of trying to parse the lightweight list row.
		if captured := reader.TestStudioTrafficSnapshotForDisplay(id, time.Time{}, true, false); len(captured) > 0 {
			rows = captured
		}
	}
	rows = filterTrafficRows(rows, s.requestFilter)
	var selected *gateway.TestStudioTraffic
	for i := range rows {
		if rows[i].ID == s.selectedRequest {
			selected = &rows[i]
			break
		}
	}
	if selected == nil {
		for i := len(rows) - 1; i >= 0; i-- {
			if strings.TrimSpace(mappingResponseBody(rows[i])) != "" {
				s.selectedRequest = rows[i].ID
				a.mappingState[id] = *s
				selected = &rows[i]
				break
			}
		}
	}
	responseFields := []mappingFieldOption{}
	if selected != nil {
		responseFields = mappingResponseFields(mappingResponseBody(*selected))
	}
	allResponseFieldCount := len(responseFields)
	responseFields = filterMappingFields(responseFields, s.responseFieldFilter)
	uiFields := mappingUIFields(tree)

	mg.Column(c.Key("field-mapping-"+id)).Margin(10, 0, 0, 0).Padding(12).
		Radius(rCard).Background(p.card).Border(1, p.line).Gap(8).Children(func() {
		mg.Row(c).AlignItems(mg.Center).Gap(8).Children(func() {
			mg.Icon(c, icLayer).FontSize(iconBody).TextColor(p.ink2)
			mg.Text(c, "接口与 UI 字段绑定").FontSize(fsBody).FontWeight(fwSemibold)
			mg.Spacer(c)
			mg.Text(c, "手动配置").FontSize(fsCaption).TextColor(p.ink3)
		})
		if selected == nil {
			mg.Text(c, "先在上方请求列表中点击“绑定字段”，再选择接口字段和页面控件。").FontSize(fsCaption).TextColor(p.ink3).LineHeight(1.25)
		} else {
			mg.Text(c, "当前请求："+firstNonEmptyText(selected.Method, "网络")+" "+firstNonEmptyText(selected.URL, selected.Host)).Font("monospace").FontSize(10.5).TextColor(p.ink3).SingleLine()
		}
		requestFilter := s.requestFilter
		mg.Row(c).Gap(6).AlignItems(mg.Center).Children(func() {
			mg.TextInput(c.Key("mapping-request-filter-"+id), &requestFilter).
				Placeholder("筛选接口名称、URL、Host").FillWidth().Label("筛选接口")
			if strings.TrimSpace(requestFilter) != "" {
				if button(c.Key("mapping-request-filter-clear-"+id), "清除", btnOpt{small: true}).Clicked() {
					requestFilter = ""
				}
			}
		})
		if requestFilter != s.requestFilter {
			s.requestFilter = requestFilter
			a.mappingState[id] = *s
		}
		if len(rows) > 0 {
			mg.Text(c, fmt.Sprintf("已捕获请求 · %d 条", len(rows))).FontSize(fsCaption).TextColor(p.ink2)
			mg.Scroll(c.Key("mapping-request-list-" + id)).MaxHeight(96).Gap(4).Children(func() {
				shown := 0
				for index := len(rows) - 1; index >= 0 && shown < 6; index-- {
					row := rows[index]
					if strings.TrimSpace(mappingResponseBody(row)) == "" {
						continue
					}
					shown++
					request := row
					card := mg.ButtonBase(c.Key(fmt.Sprintf("mapping-request-%s-%d", id, index))).Padding(6, 8).Radius(rSmall).Border(1, p.line).Background(p.card).AlignItems(mg.Start).Justify(mg.Start).FillWidth().Label("选择接口 " + request.Method + " " + request.URL)
					if selected != nil && selected.ID == request.ID {
						card.Background(p.accentTint).Border(1.5, p.accent)
					}
					if card.Clicked() {
						a.selectMappingRequest(id, request)
					}
					card.Children(func() {
						mg.Text(c, firstNonEmptyText(request.StepText, request.Method+" "+request.Host)).FontSize(fsCaption).TextColor(p.ink2).SingleLine()
					})
				}
				if shown == 0 {
					mg.Text(c, "已捕获请求，但没有响应正文；请打开“显示原始数据”或检查证书/解密状态。").FontSize(fsCaption).TextColor(p.amber).LineHeight(1.2)
				}
			})
		} else if strings.TrimSpace(requestFilter) != "" {
			mg.Text(c, fmt.Sprintf("没有匹配“%s”的接口请求，请清除筛选或换一个路径。", requestFilter)).FontSize(fsCaption).TextColor(p.ink2).LineHeight(1.2)
		}
		mg.Grid(c).Columns(2).Gap(8).Children(func() {
			mappingChoiceColumn(c, "接口响应字段", "选择 JSON 字段", responseFields, s.jsonPath, &s.responseFieldFilter, p, func(field mappingFieldOption) {
				s.jsonPath = field.Path
				if s.name == "" {
					s.name = field.Name
				}
			})
			mappingUIChoiceColumn(c, "App UI 控件", "选择页面显示字段", uiFields, s.selectedElement, p, func(element screen.Element) {
				a.selectMappingElement(id, element)
				s = a.mappingStateFor(id)
			}, func(element screen.Element) {
				a.selectMappingElement(id, element)
				s = a.mappingStateFor(id)
				s.extract = "number"
				a.mappingState[id] = *s
			})
		})
		if selected != nil && len(responseFields) == 0 {
			mg.Text(c, "当前请求没有可解析的 JSON 响应；请检查响应正文、证书解密，或选择 WebSocket JSON 帧。").FontSize(fsCaption).TextColor(p.amber).LineHeight(1.25)
		} else if len(responseFields) > 0 {
			mg.Text(c, fmt.Sprintf("已解析接口字段 · %d 个", allResponseFieldCount)).FontSize(fsCaption).TextColor(p.green)
		}
		if selected != nil && s.jsonPath != "" && s.selectedElement != "" {
			uiLabel := s.selectedElement
			for _, element := range uiFields {
				if mappingLocator(element) == s.selectedElement {
					uiLabel = firstNonEmptyText(element.Label, element.ID, element.Hint, s.selectedElement)
					break
				}
			}
			mg.Column(c).Padding(12, 10).Gap(8).Radius(rControl).Background(p.bg2).Children(func() {
				mg.Row(c).AlignItems(mg.Center).Justify(mg.Center).Gap(8).Children(func() {
					mg.Text(c, firstNonEmptyText(strings.TrimPrefix(strings.TrimPrefix(s.jsonPath, "$."), "$"), "接口字段")).Font("monospace").FontWeight(fwSemibold).TextColor(p.ink)
					mg.Text(c, "↔").FontSize(fsBody).TextColor(p.ink2)
					mg.Text(c, uiLabel).FontWeight(fwSemibold).TextColor(p.ink)
				})
				mg.Text(c, "数据校验规则").FontSize(fsCaption).TextColor(p.ink3)
				mg.Select(c.Key("mapping-extract-"+id), &s.extract, []string{"label", "content", "number"}).Label("页面值提取").FillWidth()
				if s.extract == "number" {
					mg.Text(c, "将从组合控件文本中提取首个数字进行接口对比").FontSize(10).TextColor(p.green).LineHeight(1.2)
				}
				mg.Select(c.Key("mapping-rule-"+id), &s.rule, []string{"api_value_equals_screen_value", "numeric_tolerance", "contains", "exists"}).Label("规则").FillWidth()
			})
		}
		mg.Row(c).Gap(8).Children(func() {
			if button(c, "添加绑定关系", btnOpt{small: true, kind: btnPrimary, icon: icLayer}).Disabled(selected == nil || s.jsonPath == "" || s.selectedElement == "").Clicked() {
				if selected != nil && mappingResponseBody(*selected) != "" && s.jsonPath == "" {
					s.jsonPath = mappingJSONPathSuggestion(mappingResponseBody(*selected), s.name)
				}
				a.saveFieldMapping(id, rows, tree)
			}
			if button(c, "本地推荐字段", btnOpt{small: true, icon: icSearch}).Disabled(selected == nil || s.selectedElement == "").Clicked() {
				hint := s.name
				for _, element := range uiFields {
					if mappingLocator(element) == s.selectedElement {
						hint = firstNonEmptyText(element.Label, element.ID, element.Hint, hint)
						break
					}
				}
				if selected != nil {
					s.jsonPath = mappingJSONPathSuggestion(mappingResponseBody(*selected), hint)
					if s.jsonPath == "" {
						c.Toast("未找到匹配字段，请手动选择左侧字段")
					}
				}
			}
		})
		if len(a.studio.project.Mappings) > 0 {
			mg.Text(c, fmt.Sprintf("已保存绑定关系 · %d 条", len(a.studio.project.Mappings))).FontSize(fsCaption).FontWeight(fwMedium).TextColor(p.ink2)
			for index, mapping := range a.studio.project.Mappings {
				idx := index
				mg.Row(c).Gap(5).AlignItems(mg.Center).Children(func() {
					mg.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						mg.Text(c, mapping.Name).FontSize(fsCaption).TextColor(p.ink2).SingleLine()
						mg.Text(c, mapping.Response.JSONPath+" ↔ "+mapping.Screen.Locator).Font("monospace").FontSize(10).TextColor(p.ink3).SingleLine()
					})
					if iconButton(c, icDelete, "删除映射", "删除", false).Clicked() {
						a.deleteFieldMapping(idx)
					}
				})
			}
			if button(c, "执行数据校验", btnOpt{small: true, kind: btnPrimary, icon: icPlay}).Clicked() {
				a.openTestStudioValidation(id)
			}
		}
	})
	a.mappingState[id] = *s
}

func (a *app) openTestStudioValidation(deviceID string) {
	a.page = pageTestStudio
	a.sel = deviceID
	a.studio.liveDeviceID = deviceID
	a.studio.tab = testStudioCompare
	a.runTestStudioCompare()
}

type mappingFieldOption struct {
	Path, Name, Value string
}

func mappingResponseFields(body string) []mappingFieldOption {
	var value any
	if json.Unmarshal([]byte(body), &value) != nil {
		return nil
	}
	if text, ok := value.(string); ok {
		var nested any
		if json.Unmarshal([]byte(text), &nested) == nil {
			value = nested
		}
	}
	var out []mappingFieldOption
	var walk func(any, string)
	walk = func(current any, path string) {
		switch object := current.(type) {
		case map[string]any:
			for key, child := range object {
				walk(child, path+"."+key)
			}
		case []any:
			for index, child := range object {
				walk(child, fmt.Sprintf("%s[%d]", path, index))
			}
		default:
			name := path
			if dot := strings.LastIndex(name, "."); dot >= 0 {
				name = name[dot+1:]
			}
			out = append(out, mappingFieldOption{Path: path, Name: name, Value: formatTestStudioValue(current)})
		}
	}
	walk(value, "$")
	return out
}

func filterMappingFields(fields []mappingFieldOption, filter string) []mappingFieldOption {
	filter = strings.ToLower(strings.TrimSpace(filter))
	if filter == "" {
		return fields
	}
	out := make([]mappingFieldOption, 0, len(fields))
	for _, field := range fields {
		text := strings.ToLower(strings.Join([]string{field.Path, field.Name, field.Value}, "\n"))
		if strings.Contains(text, filter) {
			out = append(out, field)
		}
	}
	return out
}

func mappingResponseBody(row gateway.TestStudioTraffic) string {
	if strings.TrimSpace(row.ResponseBody) != "" {
		return row.ResponseBody
	}
	for index := len(row.Messages) - 1; index >= 0; index-- {
		if strings.TrimSpace(row.Messages[index].Payload) != "" && !strings.HasPrefix(row.Messages[index].Payload, "<binary") {
			return row.Messages[index].Payload
		}
	}
	for index := len(row.Frames) - 1; index >= 0; index-- {
		if strings.TrimSpace(row.Frames[index].Payload) != "" && !strings.HasPrefix(row.Frames[index].Payload, "<binary") {
			return row.Frames[index].Payload
		}
	}
	return ""
}

func mappingUIFields(tree *screen.Screen) []screen.Element {
	if tree == nil {
		return nil
	}
	out := make([]screen.Element, 0, 24)
	for _, element := range tree.Elements {
		if element.Role == screen.RoleImage || firstNonEmptyText(element.Label, element.Content, element.ID, element.Hint) == "" {
			continue
		}
		out = append(out, element)
		if len(out) >= 24 {
			break
		}
	}
	return out
}

func mappingChoiceColumn(c *mg.Context, title, hint string, fields []mappingFieldOption, selected string, filter *string, p *palette, choose func(mappingFieldOption)) {
	mg.Column(c).Gap(4).Children(func() {
		mg.Text(c, title).FontWeight(fwSemibold)
		mg.Text(c, hint).FontSize(fsCaption).TextColor(p.ink3)
		mg.Row(c).Gap(6).AlignItems(mg.Center).Children(func() {
			mg.TextInput(c.Key("mapping-field-filter-"+title), filter).
				Placeholder("筛选字段名、JSONPath 或值").FillWidth().Label("筛选字段")
			if strings.TrimSpace(*filter) != "" {
				if button(c.Key("mapping-field-filter-clear-"+title), "清除", btnOpt{small: true}).Clicked() {
					*filter = ""
				}
			}
		})
		mg.Scroll(c.Key("mapping-response-fields-" + title)).MaxHeight(330).Gap(5).Children(func() {
			for index, field := range fields {
				field := field
				card := mg.ButtonBase(c.Key(fmt.Sprintf("mapping-response-field-%s-%d", title, index))).MinHeight(52).Padding(8).Radius(rControl).Border(1, p.line).Background(p.card).AlignItems(mg.Start).Justify(mg.Start).FillWidth().Label(field.Path)
				if selected == field.Path {
					card.Background(p.accentTint).Border(1.5, p.accent)
				}
				if card.Clicked() {
					choose(field)
				}
				card.Children(func() {
					mg.Column(c).Gap(2).Children(func() {
						mg.Text(c, field.Path).Font("monospace").FontSize(10).TextColor(p.ink3).SingleLine()
						mg.Text(c, field.Name).FontSize(fsBody).TextColor(p.ink).SingleLine()
						mg.Text(c, field.Value).FontSize(fsCaption).TextColor(p.ink2).SingleLine()
					})
				})
			}
			if len(fields) == 0 {
				if strings.TrimSpace(*filter) != "" {
					mg.Text(c, "没有匹配的接口字段，请换字段名、JSONPath 或值。").FontSize(fsCaption).TextColor(p.ink3)
				} else {
					mg.Text(c, "等待可解析的接口响应…").FontSize(fsCaption).TextColor(p.ink3)
				}
			}
		})
	})
}

func mappingUIChoiceColumn(c *mg.Context, title, hint string, elements []screen.Element, selected string, p *palette, choose func(screen.Element), chooseNumber func(screen.Element)) {
	mg.Column(c).Gap(4).Children(func() {
		mg.Text(c, title).FontWeight(fwSemibold)
		mg.Text(c, hint).FontSize(fsCaption).TextColor(p.ink3)
		mg.Scroll(c.Key("mapping-ui-fields-" + title)).MaxHeight(330).Gap(5).Children(func() {
			for index, element := range elements {
				element := element
				locator := mappingLocator(element)
				card := mg.ButtonBase(c.Key(fmt.Sprintf("mapping-ui-field-%s-%d", title, index))).MinHeight(52).Padding(8).Radius(rControl).Border(1, p.line).Background(p.card).AlignItems(mg.Start).Justify(mg.Start).FillWidth().Label(locator)
				if selected == locator {
					card.Background(p.green.Alpha(0.12)).Border(1.5, p.green)
				}
				if card.Clicked() {
					choose(element)
				}
				card.Children(func() {
					mg.Column(c).Gap(2).Children(func() {
						mg.Text(c, firstNonEmptyText(element.Label, element.ID, element.Hint, "未命名控件")).FontSize(fsBody).TextColor(p.ink).SingleLine()
						mg.Text(c, firstNonEmptyText(element.Content, element.Label, element.ID)).FontSize(fsCaption).TextColor(p.ink2).SingleLine()
					})
				})
				if number := firstScreenNumber(firstNonEmptyText(element.Content, element.Label)); strings.Contains(number, ".") {
					numeric := mg.ButtonBase(c.Key(fmt.Sprintf("mapping-ui-number-%s-%d", title, index))).MinHeight(40).Padding(8).Radius(rSmall).Border(1, p.line).Background(p.bg2).AlignItems(mg.Start).Justify(mg.Start).FillWidth().Label("选择数字字段 " + number)
					if numeric.Clicked() {
						chooseNumber(element)
					}
					numeric.Children(func() {
						mg.Text(c, "数字字段 · "+number).Font("monospace").FontSize(fsCaption).TextColor(p.green).SingleLine()
					})
				}
			}
			if len(elements) == 0 {
				mg.Text(c, "等待控件树…").FontSize(fsCaption).TextColor(p.ink3)
			}
		})
	})
}

// mappingJSONPathSuggestion is a deliberately local heuristic. It gives the
// manual workflow a useful suggestion even when no AI provider is configured.
func mappingJSONPathSuggestion(body, hint string) string {
	var value any
	if json.Unmarshal([]byte(body), &value) != nil {
		return ""
	}
	want := strings.ToLower(strings.Join(strings.FieldsFunc(hint, func(r rune) bool { return r < '0' || (r > '9' && r < 'A') || (r > 'Z' && r < 'a') || r > 'z' }), " "))
	var walk func(any, string) string
	walk = func(current any, path string) string {
		switch object := current.(type) {
		case map[string]any:
			for key, child := range object {
				candidate := strings.ToLower(key)
				if want != "" && (strings.Contains(want, candidate) || strings.Contains(candidate, want)) {
					return path + "." + key
				}
				if found := walk(child, path+"."+key); found != "" {
					return found
				}
			}
		case []any:
			for index, child := range object {
				if found := walk(child, fmt.Sprintf("%s[%d]", path, index)); found != "" {
					return found
				}
			}
		}
		return ""
	}
	return walk(value, "$")
}
