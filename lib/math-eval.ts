/**
 * Safe recursive-descent arithmetic expression evaluator.
 * Supports +, -, *, /, %, ^ and ** (right-associative exponentiation),
 * unary +/-, parentheses, decimals, and scientific notation (e.g. 1.5e-3).
 */
export function evaluateMathExpression(expr: string): number {
  let pos = 0;
  const len = expr.length;

  function skipWs() {
    while (pos < len && /\s/.test(expr[pos])) pos++;
  }

  function parseNumber(): number {
    skipWs();
    const start = pos;
    let hasDigits = false;

    while (pos < len && expr[pos] >= '0' && expr[pos] <= '9') {
      hasDigits = true;
      pos++;
    }
    if (pos < len && expr[pos] === '.') {
      pos++;
      while (pos < len && expr[pos] >= '0' && expr[pos] <= '9') {
        hasDigits = true;
        pos++;
      }
    }
    if (!hasDigits) {
      throw new Error(`Očekivan broj na poziciji ${pos}`);
    }
    if (pos < len && (expr[pos] === 'e' || expr[pos] === 'E')) {
      const expStart = pos;
      pos++;
      if (pos < len && (expr[pos] === '+' || expr[pos] === '-')) pos++;
      let expDigits = false;
      while (pos < len && expr[pos] >= '0' && expr[pos] <= '9') {
        expDigits = true;
        pos++;
      }
      if (!expDigits) {
        pos = expStart;
      }
    }

    const num = Number(expr.slice(start, pos));
    if (!Number.isFinite(num)) {
      throw new Error('Neispravan broj');
    }
    return num;
  }

  function parsePrimary(): number {
    skipWs();
    if (pos < len && expr[pos] === '(') {
      pos++;
      const val = parseAddSub();
      skipWs();
      if (pos >= len || expr[pos] !== ')') {
        throw new Error('Nedostaje zatvorena zagrada');
      }
      pos++;
      return val;
    }
    return parseNumber();
  }

  function parsePower(): number {
    const base = parsePrimary();
    skipWs();
    if (expr.slice(pos, pos + 2) === '**') {
      pos += 2;
      return base ** parseUnary();
    }
    if (pos < len && expr[pos] === '^') {
      pos++;
      return base ** parseUnary();
    }
    return base;
  }

  function parseUnary(): number {
    skipWs();
    if (pos < len && expr[pos] === '+') {
      pos++;
      return parseUnary();
    }
    if (pos < len && expr[pos] === '-') {
      pos++;
      return -parseUnary();
    }
    return parsePower();
  }

  function parseMulDiv(): number {
    let left = parseUnary();
    while (true) {
      skipWs();
      if (pos < len && expr[pos] === '*' && expr[pos + 1] !== '*') {
        pos++;
        left *= parseUnary();
      } else if (pos < len && expr[pos] === '/') {
        pos++;
        left /= parseUnary();
      } else if (pos < len && expr[pos] === '%') {
        pos++;
        left %= parseUnary();
      } else {
        break;
      }
    }
    return left;
  }

  function parseAddSub(): number {
    let left = parseMulDiv();
    while (true) {
      skipWs();
      if (pos < len && expr[pos] === '+') {
        pos++;
        left += parseMulDiv();
      } else if (pos < len && expr[pos] === '-') {
        pos++;
        left -= parseMulDiv();
      } else {
        break;
      }
    }
    return left;
  }

  const result = parseAddSub();
  skipWs();
  if (pos < len) {
    throw new Error(`Neočekivani znak "${expr[pos]}"`);
  }
  if (!Number.isFinite(result)) {
    throw new Error('Rezultat nije konačan broj');
  }
  return result;
}
