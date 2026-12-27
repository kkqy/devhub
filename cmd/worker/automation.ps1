$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
try {
    $data = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadToEnd())) | ConvertFrom-Json
    $a = $data.args
    if ($data.op -eq 'clipboard') {
        Add-Type -AssemblyName System.Windows.Forms
        if ($a.Action -eq 'set') {
            if ($a.Text.Length -eq 0) { [Windows.Forms.Clipboard]::Clear() }
            else { [Windows.Forms.Clipboard]::SetText($a.Text) }
        } elseif ($a.Action -ne 'get') { throw '剪贴板操作仅支持 get 或 set' }
        @{text=[Windows.Forms.Clipboard]::GetText()} | ConvertTo-Json -Compress
        exit 0
    }
    Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes
    $element = [System.Windows.Automation.AutomationElement]
    $all = [System.Windows.Automation.Condition]::TrueCondition
    if ($data.op -eq 'window') {
        if ($a.Action -notin 'list','wait') { throw '窗口操作仅支持 list、wait、move 或 activate' }
        do {
            $items = @()
            $windows = $element::RootElement.FindAll([System.Windows.Automation.TreeScope]::Children, $all)
            foreach ($w in $windows) {
                $item = $w.Current
                if ($a.Title -and !$item.Name.Contains($a.Title)) { continue }
                if ($a.Handle -and $item.NativeWindowHandle -ne $a.Handle) { continue }
                $items += @{handle=$item.NativeWindowHandle;title=$item.Name;pid=$item.ProcessId}
            }
            if ($items.Count -gt 0 -or $a.Action -eq 'list') { break }
            Start-Sleep -Milliseconds 300
        } while ($true)
        @{windows=$items} | ConvertTo-Json -Depth 5 -Compress
        exit 0
    }
    if (!$a.Handle) { throw '请先用 window 获取窗口句柄' }
    # 先初始化自动化根节点，再加载系统代理。否则某些 WinForms 输入框和按钮只报告为 Pane。
    [void][System.Windows.Automation.AutomationElement]::RootElement
    Add-Type -AssemblyName UIAutomationClientsideProviders
    [System.Windows.Automation.ClientSettings]::RegisterClientSideProviders([UIAutomationClientsideProviders.UIAutomationClientSideProviders]::ClientSideProviderDescriptionTable)
    $root = $element::FromHandle([IntPtr]::new([long]$a.Handle))
    $items = @()
    $selected = $null
    if ($a.Limit -le 0) { $a.Limit = 100 }
    $controls = $root.FindAll([System.Windows.Automation.TreeScope]::Descendants,$all)
    foreach ($control in $controls) {
        $c = $control.Current
        $type = $c.ControlType.ProgrammaticName -replace '^ControlType\.',''
        if ($a.Name -and $c.Name -ne $a.Name) { continue }
        if ($a.automation_id -and $c.AutomationId -ne $a.automation_id) { continue }
        if ($a.control_type -and $type -ne $a.control_type) { continue }
        $rect = $c.BoundingRectangle
        $items += @{name=$c.Name;automation_id=$c.AutomationId;control_type=$type;enabled=$c.IsEnabled;offscreen=$c.IsOffscreen;bounds=$rect.ToString()}
        $selected = $control
        if ($items.Count -ge $a.Limit -and $a.Action -eq 'list') { break }
        if ($a.Action -ne 'list' -and $items.Count -gt 1) { throw '匹配多个控件，请缩小范围' }
    }
    if ($a.Action -eq 'list') {
        @{controls=$items} | ConvertTo-Json -Depth 5 -Compress
        exit 0
    }
    if (!$selected) { throw '未找到匹配的控件' }
    switch ($a.Action) {
        'invoke' { $selected.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern).Invoke() }
        'focus' { $selected.SetFocus() }
        'select' { $selected.GetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern).Select() }
        'toggle' { $selected.GetCurrentPattern([System.Windows.Automation.TogglePattern]::Pattern).Toggle() }
        'set_value' { $selected.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern).SetValue($a.Text) }
        default { throw '不支持的 UI 操作' }
    }
    @{ok=$true} | ConvertTo-Json -Compress
} catch {
    [Console]::WriteLine($_.Exception.Message)
    exit 1
}
