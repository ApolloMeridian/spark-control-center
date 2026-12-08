import { forwardRef, useEffect, useImperativeHandle, useRef } from "react";
import * as monaco from "monaco-editor";
import EditorWorker from "monaco-editor/editor/editor.worker.js?worker";
import { SQL_RELATION_DRAG_TYPE } from "./SqlCatalog";

const browser = self as typeof self & { MonacoEnvironment?: monaco.Environment };
browser.MonacoEnvironment ??= { getWorker: () => new EditorWorker() };

export interface SqlEditorHandle {
  executionText(): string;
  showSyntaxError(line: number, column: number, message: string): void;
}

interface SqlEditorProps {
  value: string;
  onChange: (sql: string) => void;
  onRun: () => void;
  completions?: string[];
  catalogName?: string;
}

const maintenanceSnippets = [
  ["rewrite_data_files", 'table => \'${1:namespace.table}\', strategy => \'${2:binpack}\''],
  ["rewrite_manifests", 'table => \'${1:namespace.table}\''],
  ["expire_snapshots", 'table => \'${1:namespace.table}\', retain_last => ${2:2}'],
  ["remove_orphan_files", 'table => \'${1:namespace.table}\', dry_run => true'],
];

const SqlEditor = forwardRef<SqlEditorHandle, SqlEditorProps>(function SqlEditor({ value, onChange, onRun, completions, catalogName = "polaris" }, ref) {
  const host = useRef<HTMLDivElement>(null);
  const instance = useRef<monaco.editor.IStandaloneCodeEditor>();
  const submitted = useRef<{ version: number; line: number; column: number }>();
  const current = useRef({ value, onChange, onRun, completions, catalogName });
  current.current = { value, onChange, onRun, completions, catalogName };

  useImperativeHandle(ref, () => ({
    executionText() {
      const editor = instance.current;
      const selection = editor?.getSelection();
      const model = editor?.getModel();
      if (model) {
        monaco.editor.setModelMarkers(model, "spark-sql", []);
        const start = selection?.getStartPosition();
        const selected = start && selection && !selection.isEmpty();
        submitted.current = { version: model.getVersionId(), line: selected ? start.lineNumber : 1, column: selected ? start.column : 1 };
        if (selected) return model.getValueInRange(selection);
      }
      return model?.getValue() ?? current.current.value;
    },
    showSyntaxError(line, column, message) {
      const editor = instance.current;
      const model = editor?.getModel();
      const start = submitted.current;
      if (!model || !start || model.getVersionId() !== start.version) return;
      const position = model.validatePosition({ lineNumber: start.line + line - 1, column: line === 1 ? start.column + column - 1 : column });
      const word = model.getWordAtPosition(position);
      const endColumn = word?.endColumn ?? Math.min(position.column + 1, model.getLineMaxColumn(position.lineNumber));
      monaco.editor.setModelMarkers(model, "spark-sql", [{
        severity: monaco.MarkerSeverity.Error, message,
        startLineNumber: position.lineNumber, startColumn: word?.startColumn ?? position.column,
        endLineNumber: position.lineNumber, endColumn,
      }]);
      editor?.revealPositionInCenterIfOutsideViewport(position);
    },
  }), []);

  useEffect(() => {
    if (!host.current) return;
    const model = monaco.editor.createModel(current.current.value, "sql");
    const editor = monaco.editor.create(host.current, {
      model,
      ariaLabel: "SQL",
      automaticLayout: true,
      minimap: { enabled: false },
      scrollBeyondLastLine: false,
      fontSize: 13,
      tabSize: 2,
      padding: { top: 8 },
      editContext: false,
    });
    instance.current = editor;
    const listener = model.onDidChangeContent(() => {
      monaco.editor.setModelMarkers(model, "spark-sql", []);
      current.current.onChange(model.getValue());
    });
    const autocomplete = monaco.languages.registerCompletionItemProvider("sql", {
      provideCompletionItems(candidate, position) {
        if (candidate !== model) return { suggestions: [] };
        const word = model.getWordUntilPosition(position);
        const range = new monaco.Range(position.lineNumber, word.startColumn, position.lineNumber, word.endColumn);
        return { suggestions: [
          ...[...new Set(current.current.completions ?? [])].slice(0, 3000).map((name) => ({
            label: name, kind: monaco.languages.CompletionItemKind.Field, insertText: name, range,
            filterText: name.replaceAll("`", ""),
          })),
          ...maintenanceSnippets.map(([procedure, args]) => ({
            label: `CALL ${current.current.catalogName}.system.${procedure}`, kind: monaco.languages.CompletionItemKind.Snippet,
            insertText: `CALL ${current.current.catalogName}.system.${procedure}(${args});`, range,
            insertTextRules: monaco.languages.CompletionItemInsertTextRule.InsertAsSnippet,
          })),
        ] };
      },
    });
    editor.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.Enter, () => current.current.onRun());
    return () => {
      instance.current = undefined;
      listener.dispose();
      autocomplete.dispose();
      editor.dispose();
      model.dispose();
    };
  }, []);

  useEffect(() => {
    const editor = instance.current;
    if (editor && editor.getValue() !== value) editor.setValue(value);
  }, [value]);

  return <div className="sql-editor" ref={host}
    onDragOver={(event) => {
      if (!event.dataTransfer.types.includes(SQL_RELATION_DRAG_TYPE)) return;
      event.preventDefault();
      event.dataTransfer.dropEffect = "copy";
      const editor = instance.current;
      const position = editor?.getTargetAtClientPoint(event.clientX, event.clientY)?.position;
      if (position) {
        editor?.focus();
        editor?.setPosition(position);
      }
    }}
    onDrop={(event) => {
      const text = event.dataTransfer.getData(SQL_RELATION_DRAG_TYPE);
      if (!text) return;
      event.preventDefault();
      const editor = instance.current;
      const position = editor?.getTargetAtClientPoint(event.clientX, event.clientY)?.position ?? editor?.getPosition();
      if (!editor || !position) return;
      editor.pushUndoStop();
      editor.executeEdits("catalog", [{ range: monaco.Range.fromPositions(position), text }]);
      editor.pushUndoStop();
      editor.focus();
    }} />;
});

export default SqlEditor;
