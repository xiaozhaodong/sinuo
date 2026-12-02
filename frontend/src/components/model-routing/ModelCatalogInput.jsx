import { useRef, useState } from 'react';
import { ChevronDown } from 'lucide-react';

const ModelCatalogInput = ({ id, inputRef, value, onChange, catalog, disabled, placeholder }) => {
  const fallbackRef = useRef(null);
  const fieldRef = inputRef || fallbackRef;
  const listRef = useRef(null);
  const [open, setOpen] = useState(false);
  const [showAll, setShowAll] = useState(false);
  const [activeIndex, setActiveIndex] = useState(-1);
  const query = showAll ? '' : value.trim().toLowerCase();
  const suggestions = query ? catalog.filter((model) => (
    model.id.toLowerCase().includes(query) || model.display_name?.toLowerCase().includes(query)
  )) : catalog;
  const expanded = open && !disabled && suggestions.length > 0;
  const listId = `${id}-catalog`;

  const close = () => {
    setOpen(false);
    setShowAll(false);
    setActiveIndex(-1);
  };
  const select = (model) => {
    onChange(model.id);
    close();
    fieldRef.current?.focus();
  };
  const handleKeyDown = (event) => {
    if (event.key === 'Escape' && expanded) {
      event.preventDefault();
      event.stopPropagation();
      close();
    } else if (event.key === 'Enter' && expanded && activeIndex >= 0 && suggestions[activeIndex]) {
      event.preventDefault();
      select(suggestions[activeIndex]);
    } else if ((event.key === 'ArrowDown' || event.key === 'ArrowUp') && suggestions.length > 0) {
      event.preventDefault();
      const next = event.key === 'ArrowDown'
        ? Math.min(activeIndex + 1, suggestions.length - 1)
        : activeIndex < 0 ? suggestions.length - 1 : Math.max(0, activeIndex - 1);
      setOpen(true);
      setActiveIndex(next);
      requestAnimationFrame(() => listRef.current?.children[next]?.scrollIntoView({ block: 'nearest' }));
    }
  };

  return (
    <div className="relative min-w-0" onBlur={(event) => { if (!event.currentTarget.contains(event.relatedTarget)) close(); }}>
      <input
        id={id} ref={fieldRef} type="text" value={value} disabled={disabled} placeholder={placeholder} autoComplete="off"
        className={`desk-field w-full font-mono ${catalog.length ? 'pr-7' : ''}`}
        role="combobox" aria-autocomplete="list" aria-expanded={expanded} aria-controls={expanded ? listId : undefined}
        aria-activedescendant={expanded && suggestions[activeIndex] ? `${listId}-${activeIndex}` : undefined}
        onKeyDown={handleKeyDown} onClick={() => setOpen(true)}
        onChange={(event) => { onChange(event.target.value); setShowAll(false); setOpen(true); setActiveIndex(-1); }}
      />
      {catalog.length > 0 && (
        <button type="button" aria-label="浏览模型目录" title="浏览模型目录" disabled={disabled}
          className="absolute right-1 top-0.5 rounded p-0.5 text-fg-muted hover:bg-surface-mut disabled:opacity-50"
          onMouseDown={(event) => event.preventDefault()}
          onKeyDown={(event) => { if (event.key === 'Escape' && expanded) { event.stopPropagation(); close(); fieldRef.current?.focus(); } }}
          onClick={() => { setOpen(!expanded); setShowAll(!expanded); setActiveIndex(-1); fieldRef.current?.focus(); }}>
          <ChevronDown size={15} />
        </button>
      )}
      {expanded && (
        <ul id={listId} ref={listRef} role="listbox" aria-label="模型目录" className="absolute inset-x-0 top-full z-10 mt-1 max-h-48 overflow-y-auto rounded-md border border-line bg-surface py-1 shadow-lg">
          {suggestions.map((model, index) => (
            <li id={`${listId}-${index}`} role="option" aria-selected={activeIndex === index} key={model.id}
              className="flex cursor-pointer items-center gap-2 px-2.5 py-1.5 text-xs hover:bg-surface-mut aria-selected:bg-accent-soft"
              title={model.id} onMouseDown={(event) => event.preventDefault()} onClick={() => select(model)}>
              <div className="min-w-0 flex-1">
                <div className="truncate font-mono text-fg">{model.id}</div>
                {model.display_name && model.display_name !== model.id && <div className="truncate text-[11px] text-fg-muted">{model.display_name}</div>}
              </div>
              <span className={`shrink-0 rounded border px-1.5 text-[10.5px] leading-4 ${model.bound ? 'tone-slate' : 'tone-indigo'}`}>
                {model.bound ? '已绑定' : '未绑定'}
              </span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
};

export default ModelCatalogInput;
