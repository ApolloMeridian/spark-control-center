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
}

const SqlEditor = forwardRef<SqlEditorHandle, SqlEditorProps>(function SqlEditor({ value, onChange, onRun }, ref) {
  const host = useRef<HTMLDivElement>(null);
  const instance = useRef<monaco.editor.IStandaloneCodeEditor>();
  const submitted = useRef<{ version: number; line: number; column: number }>();
  const current = useRef({ value, onChange, onRun });
  current.current = { value, onChange, onRun };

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
    editor.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.Enter, () => current.current.onRun());
    return () => {
      instance.current = undefined;
      listener.dispose();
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
