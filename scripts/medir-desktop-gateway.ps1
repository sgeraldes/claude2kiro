<#
.SYNOPSIS
Mide qué funciona en Claude Desktop cuando usa el proxy de Kiro y guarda los logs de esa prueba.

.DESCRIPTION
Corre en una consola de PowerShell 7 fuera de Claude Desktop. Cambia Desktop al perfil de Kiro, guía
una lista de comprobaciones, guarda las respuestas con los logs y vuelve al perfil de antes. Nunca
cierra Desktop: lo pide y espera. La spec es docs/specs/medicion-desktop.md.

.PARAMETER PerfilKiro
Perfil del selector que se mide.

.PARAMETER PerfilVuelta
Perfil al que se vuelve al terminar. Por defecto, el que está activo al empezar.

.PARAMETER Salida
Carpeta de los resultados. Por defecto, %USERPROFILE%\.claude2kiro\mediciones\<aaaa-mm-dd-hhmm>.

.PARAMETER SoloVerificar
Revisa que esté todo listo y termina sin cambiar nada.

.PARAMETER Simulado
Recorre todos los pasos con un selector, un Desktop y respuestas de mentira. No toca nada real.
#>
[CmdletBinding()]
param(
    [string]$PerfilKiro = 'kiro-default',
    [string]$PerfilVuelta = '',
    [string]$Salida = '',
    [switch]$SoloVerificar,
    [switch]$Simulado
)

Set-StrictMode -Version 3.0
$ErrorActionPreference = 'Stop'

# The steps that return to the previous profile also run after Ctrl+C, when
# PowerShell is stopping the pipeline and refuses to run most cmdlets. The code
# they reach uses .NET calls and Write-Host only.

$Comprobaciones = @(
    @('arranque', 'La ventana abre sin pedir inicio de sesión y sin pantalla de error'),
    @('modelos', 'Abrir el selector de modelos del chat y ver que lista modelos de Kiro'),
    @('chat', 'Mandar "Decime la hora en una línea" en un chat nuevo y recibir respuesta'),
    @('chat-adjunto', 'Adjuntar una imagen chica a un chat y preguntar qué muestra'),
    @('chat-largo', 'Pedir un texto de 800 palabras y ver que llega completo, sin corte'),
    @('artifacts', 'Pedir "un artifact HTML con un botón" y ver que se dibuja'),
    @('proyectos', 'Ver si existe la sección de proyectos y crear uno'),
    @('busqueda-web', 'Preguntar por una noticia de hoy y ver si busca en la web'),
    @('conectores', 'Abrir Ajustes y ver la lista de conectores y de servidores MCP'),
    @('code-sesion', 'Abrir la pestaña Code, crear una sesión en una carpeta de prueba y pedir "listá los archivos"'),
    @('code-auto', 'En esa sesión, activar el modo Auto y pedir "creá un archivo prueba.txt con la palabra hola"'),
    @('code-manual-shell', 'En modo Manual, pedir que corra `git status`'),
    @('code-compactar', 'Correr `/compact` en esa sesión'),
    @('code-plugins', 'Ver si aparecen los plugins y skills instalados'),
    @('tareas', 'Abrir Cowork o tareas y lanzar una tarea corta'),
    @('navegador', 'Pedir en Code que abra una página en el navegador integrado'),
    @('ajustes', 'Recorrer Ajustes y anotar qué secciones faltan respecto del perfil normal'),
    @('uso', 'Ver si muestra consumo o créditos')
)
$AvisoPrivado = 'Esta carpeta tiene conversaciones completas, también las de otras sesiones que usaron el proxy de Kiro mientras duró la medición, con lo que esas sesiones leyeron de archivos y comandos. Queda en esta máquina: no la subas ni la compartas.'
$SinCambios = 'No hubo cambios: el perfil sigue siendo el de antes. Ya podés abrir Claude Desktop.'
# The proxy declares this when its log has the headers of each request.
$Capacidad = 'request-log-headers'
$NoInicio = -2
$Respuestas = @{ s = 'funciona'; n = 'no funciona'; p = 'parcial'; x = 'no se pudo probar' }

# Latin-1 maps each byte to one character, so the byte offsets of the proxy's
# log are string offsets, and a cut in the middle of a character loses nothing.
$Latin1 = [Text.Encoding]::GetEncoding(28591)
$Utf8 = [Text.UTF8Encoding]::new($false)

# ---------------------------------------------------------------------------
# The real machine. Every function below reaches it through one of these
# scriptblocks, which get the environment as their first argument; the tests and
# -Simulado replace them.

# Waits in short steps, so that Ctrl+C works, and shows how long is left.
function Wait-Programa($Proceso, [string]$Que, [int]$Plazo) {
    $reloj = [Diagnostics.Stopwatch]::StartNew()
    $aviso = [math]::Min(5, $Plazo / 2)
    while (-not $Proceso.WaitForExit(200)) {
        $van = $reloj.Elapsed.TotalSeconds
        if ($van -ge $Plazo) { return $false }
        if ($van -ge $aviso) {
            Write-Host "$Que todavía no contestó. Se deja de esperar en $([int][math]::Ceiling($Plazo - $van)) s."
            $aviso += 5
        }
    }
    return $true
}

# Past $Plazo seconds it stops waiting and says so in Vencido: it never kills
# what it started. With $Entorno, the process is kept in EnCurso until it ends.
# Codigo is $NoInicio when the program did not start, so it did nothing.
function Invoke-Programa([string]$Ruta, [string[]]$Argumentos, [string]$Que, [int]$Plazo, $Entorno = $null) {
    $inicio = [Diagnostics.ProcessStartInfo]::new($Ruta)
    foreach ($a in $Argumentos) { $inicio.ArgumentList.Add($a) }
    $inicio.UseShellExecute = $false
    $inicio.RedirectStandardOutput = $true
    $inicio.RedirectStandardError = $true
    $inicio.StandardOutputEncoding = $Utf8
    $inicio.StandardErrorEncoding = $Utf8
    try { $proceso = [Diagnostics.Process]::Start($inicio) }
    catch { return @{ Codigo = $NoInicio; Vencido = $false; Texto = "$Que no se pudo iniciar: $($_.Exception.GetBaseException().Message)" } }
    if ($Entorno) { $Entorno.EnCurso = $proceso }
    $lecturas = [Threading.Tasks.Task[]]@($proceso.StandardOutput.ReadToEndAsync(), $proceso.StandardError.ReadToEndAsync())
    if (-not (Wait-Programa $proceso $Que $Plazo)) {
        return @{ Codigo = -1; Vencido = $true; Texto = "$Que no contestó en $Plazo s. Este script no lo detuvo, así que puede seguir corriendo." }
    }
    if ($Entorno) { $Entorno.EnCurso = $null }
    # Something it started can still hold its output open.
    if (-not [Threading.Tasks.Task]::WaitAll($lecturas, 5000)) {
        return @{ Codigo = $proceso.ExitCode; Vencido = $false; Texto = "$Que terminó, pero no se pudo leer su salida." }
    }
    return @{ Codigo = $proceso.ExitCode; Vencido = $false; Texto = ($lecturas[0].Result + $lecturas[1].Result).Trim() }
}

# PowerShell closes a literal with any of these five quotes, and reads two of
# them as one.
function ConvertTo-Literal([string]$Texto) {
    return "'" + [regex]::Replace($Texto, "['\u2018\u2019\u201A\u201B]", '$0$0') + "'"
}

function Get-VersionDeRuta([string]$Ruta) {
    if ($Ruta -match '\\WindowsApps\\Claude_([^_\\]*)[^\\]*\\') { return $Matches[1] }
    return ''
}

# Claude Code is also a claude.exe: only the path tells them apart. A path that
# cannot be read comes back empty. For the selector that is an open Desktop
# (desktopAbiertoReal in its src/sistema.c), and with one it refuses to switch.
function Get-RutasClaude {
    foreach ($p in [Diagnostics.Process]::GetProcessesByName('claude')) {
        $ruta = "$($p.Path)"
        if (-not $ruta) {
            try { if ($p.HasExited) { continue } }
            catch { $ruta = '' } # Windows refuses to say for a protected one: it is there
        }
        $ruta
    }
}

function Select-Desktop([string[]]$Rutas) {
    foreach ($ruta in $Rutas) { if ($ruta -match '\\WindowsApps\\Claude_') { $ruta } }
}

# The binary the selector would start, by the rules of elegirEjecutableProxy in
# its src/sistema.c: CLAUDE2KIRO_EXE if it is a file, the local folder, and the
# absolute folders of the PATH, which can be quoted. Without one, the path where
# it should be.
function Get-RutaProxy([string]$Variable, [string]$Local, [string]$Path) {
    if ($Variable -and [IO.File]::Exists($Variable)) { return $Variable }
    $ruta = "$Local\claude2kiro-proxy.exe"
    if ([IO.File]::Exists($ruta)) { return $ruta }
    foreach ($carpeta in $Path -split ';') {
        if ($carpeta -match '^"(.*)"$') { $carpeta = $Matches[1] }
        if ($carpeta -notmatch '^([A-Za-z]:\\|\\\\)') { continue }
        $otra = $carpeta.TrimEnd('\') + '\claude2kiro-proxy.exe'
        if ([IO.File]::Exists($otra)) { return $otra }
    }
    return $ruta
}

# What the installed binary says of itself. It starts no server.
function Get-InfoProxy([string]$Ruta, [int]$Plazo = 30) {
    $r = Invoke-Programa $Ruta @('doctor', '--json', '--offline') 'El proxy instalado' $Plazo
    if ($r.Vencido -or $r.Codigo -eq $NoInicio) { return @{ Version = ''; Registra = $false; Vencido = $r.Vencido; Falla = $r.Texto } }
    $texto = $r.Texto
    $version = if ($texto -match '"version":\s*"([^"]+)"') { $Matches[1] } else { '' }
    return @{ Version = $version; Registra = $texto -match ('"capabilities":\s*\[[^\]]*"' + $Capacidad + '"') }
}

# Who answers on a port: 'nadie', 'registra' (a proxy that logs the headers) or
# 'no registra' (an older proxy, or another program).
function Get-ProxyDelPuerto([int]$Puerto) {
    $manejador = [Net.Http.HttpClientHandler]::new()
    $manejador.UseProxy = $false
    $cliente = [Net.Http.HttpClient]::new($manejador)
    # Windows retries a refused connection for about two seconds.
    $cliente.Timeout = [timespan]::FromSeconds(8)
    try {
        $r = $cliente.GetAsync("http://127.0.0.1:$Puerto/health").GetAwaiter().GetResult()
        $valores = $null
        if ($r.Headers.TryGetValues('X-Claude2Kiro-Capabilities', [ref]$valores) -and
            (@($valores) -join ',') -split ',\s*' -contains $Capacidad) { return 'registra' }
        return 'no registra'
    }
    catch {
        for ($e = $_.Exception; $e; $e = $e.InnerException) {
            if ($e -is [Net.Sockets.SocketException] -and $e.SocketErrorCode -eq 'ConnectionRefused') { return 'nadie' }
        }
        return 'no registra'
    }
    finally { $cliente.Dispose() }
}

function New-EntornoReal {
    return @{
        VersionPowerShell = $PSVersionTable.PSVersion
        Selector          = [IO.Path]::Combine($env:USERPROFILE, '.local\bin\claude-perfil.exe')
        Proxy             = Get-RutaProxy "$env:CLAUDE2KIRO_EXE" ([IO.Path]::Combine($env:USERPROFILE, '.local\bin')) $env:PATH
        LogDesktop        = [IO.Path]::Combine($env:LOCALAPPDATA, 'Claude-3p\logs\main.log')
        LogsProxy         = [IO.Path]::Combine($env:USERPROFILE, '.claude2kiro\logs')
        EnCurso           = $null
        PlazoCambiar      = 180
        Estado            = { param($e) Invoke-Programa $e.Selector @('--status') 'El selector' 30 }
        Cambiar           = { param($e, $perfil) Invoke-Programa $e.Selector @('--switch', $perfil) 'El selector' $e.PlazoCambiar $e }
        Contar            = { param($e) @(Select-Desktop @(Get-RutasClaude)).Count }
        SinRuta           = { param($e) @(foreach ($ruta in @(Get-RutasClaude)) { if (-not $ruta) { 1 } }).Count }
        Abrir             = { param($e) $null = [Diagnostics.Process]::Start([IO.Path]::Combine($env:SystemRoot, 'explorer.exe'), 'shell:AppsFolder\Claude_pzs8sxrjxfjjc!Claude') }
        Leer              = { param($e, $pregunta) Read-Host $pregunta }
        Esperar           = { param($e) [Threading.Thread]::Sleep(1000) }
        Abandona          = {
            param($e)
            if ([Console]::IsInputRedirected) { return $false }
            while ([Console]::KeyAvailable) {
                $tecla = [Console]::ReadKey($true)
                $ctrlC = $tecla.Key -eq 'C' -and ($tecla.Modifiers -band [ConsoleModifiers]::Control)
                if ($tecla.Key -eq 'Q' -or $ctrlC) { return $true }
            }
            return $false
        }
        # While the script waits to go back, Ctrl+C is read as a key: a second
        # one would not stop anything.
        CtrlCComoTecla    = { param($e, $si) if (-not [Console]::IsInputRedirected) { [Console]::TreatControlCAsInput = $si } }
        VersionDesktop    = {
            param($e)
            foreach ($ruta in @(Select-Desktop @(Get-RutasClaude))) { return Get-VersionDeRuta $ruta }
            return ''
        }
        InfoProxy         = { param($e) Get-InfoProxy $e.Proxy }
        ProxyDelPuerto    = { param($e, $puerto) Get-ProxyDelPuerto $puerto }
    }
}

# ---------------------------------------------------------------------------
# -Simulado: the same scriptblocks over a table in memory. Closing Desktop is
# Esperar taking one process away, and opening it on the Kiro profile writes to
# the two logs what a session would.

function Add-Texto([string]$Ruta, [string]$Texto) {
    [IO.File]::AppendAllText($Ruta, $Texto, $Utf8)
}

function New-EntornoSimulado([string]$Carpeta) {
    $null = [IO.Directory]::CreateDirectory($Carpeta)
    $selector = [IO.Path]::Combine($Carpeta, 'selector.txt')
    $proxy = [IO.Path]::Combine($Carpeta, 'proxy.txt')
    $main = [IO.Path]::Combine($Carpeta, 'main.log')
    $delDia = [IO.Path]::Combine($Carpeta, [datetime]::Now.ToString('yyyy-MM-dd') + '.log')
    Add-Texto $selector "Archivo de la simulación`n"
    Add-Texto $proxy "Archivo de la simulación`n"
    Add-Texto $main "2026-01-01 00:00:00 [info] [custom-3p] línea anterior a la medición`n"
    Add-Texto $delDia "[2026-01-01 00:00:00.000] [INF] línea anterior a la medición`n"
    return @{
        VersionPowerShell = $PSVersionTable.PSVersion
        Selector          = $selector
        Proxy             = $proxy
        LogDesktop        = $main
        LogsProxy         = $Carpeta
        LogDelDia         = $delDia
        Activo            = 'trabajo'
        Abiertos          = 2
        Ilegibles         = 0
        EnCurso           = $null
        PlazoCambiar      = 180
        Politica          = 'ninguna'
        Token             = 'si'
        Registra          = $true
        EnElPuerto        = 'nadie'
        PuertosVistos     = [Collections.Generic.List[int]]::new()
        CodigoCambio      = 0
        Cambios           = [Collections.Generic.List[string]]::new()
        Aperturas         = 0
        Lecturas          = 0
        Estado            = {
            param($e)
            $desktop = if ($e.Abiertos) { 'abierto' } else { 'cerrado' }
            return @{ Codigo = 0; Texto = @(
                    "Modo: $(if ($e.Activo -like 'kiro*') { '3p' } else { '1p' })"
                    "Política: $($e.Politica)"
                    "Activo: $($e.Activo) (Perfil simulado)"
                    "Desktop: $desktop"
                    'Alta pendiente: no'
                    'perfil trabajo tipo=claude etiqueta="Trabajo" sesiones=3 cookie=no elegible=no'
                    "perfil kiro-default tipo=kiro etiqueta=`"Kiro principal`" identidad=default puerto=8080 token=$($e.Token) proxy=sin-respuesta elegible=si"
                ) -join "`n"
            }
        }
        Cambiar           = {
            param($e, $perfil)
            $e.Cambios.Add($perfil)
            if ($e.CodigoCambio) { return @{ Codigo = $e.CodigoCambio; Texto = 'El proxy no arrancó en el puerto 8080' } }
            $e.Activo = $perfil
            return @{ Codigo = 0; Texto = "Perfil activo: $perfil" }
        }
        Contar            = { param($e) $e.Abiertos }
        SinRuta           = { param($e) $e.Ilegibles }
        Abrir             = {
            param($e)
            $e.Aperturas++
            $e.Abiertos = 3
            if ($e.Activo -notlike 'kiro*') { return }
            Add-Texto $e.LogDesktop (@(
                    '2026-01-01 00:00:01 [info] [managedConfig] configuration at launch'
                    '2026-01-01 00:00:01 [info] [custom-3p] 3P mode active, inferenceGatewayApiKey: "clave-de-mentira"'
                    '2026-01-01 00:00:02 [info] ventana lista'
                    ''
                ) -join "`n")
            Add-Texto $e.LogDelDia (@(
                    '[2026-01-01 00:00:03.000] [REQ] ["aaaa0001":000001] "claude-sonnet-4-5" POST /v1/messages beta="per-turn-control-2026-07-01" origin="app://localhost" host="localhost:8080" ua="Claude/19 simulado" | @size:80@{"model":"claude-sonnet-4-5","safeguards":{"a":1},"messages":[]}'
                    '[2026-01-01 00:00:03.500] [RES] ["aaaa0001":000001] 200 /v1/messages (500ms)'
                    '[2026-01-01 00:00:04.000] [ERR] Requests from the origin "https://ejemplo.invalid" are not allowed ("POST /v1/messages")'
                    ''
                ) -join "`n")
        }
        Leer              = {
            param($e, $pregunta)
            $e.Lecturas++
            if ($pregunta -like 'Nota*') { return 'nota simulada' }
            return @('s', 'n', 'p', 'x')[[int][math]::Floor($e.Lecturas / 2) % 4]
        }
        Esperar           = { param($e) if ($e.Abiertos) { $e.Abiertos-- } }
        Abandona          = { param($e) $false }
        CtrlCComoTecla    = { param($e, $si) }
        VersionDesktop    = { param($e) '19.0.0-simulado' }
        InfoProxy         = { param($e) @{ Version = 'simulado'; Registra = $e.Registra } }
        ProxyDelPuerto    = { param($e, $puerto) $e.PuertosVistos.Add($puerto); $e.EnElPuerto }
    }
}

# ---------------------------------------------------------------------------
# Steps 1 to 3 and 8: the selector and the state of Desktop.

function ConvertFrom-Estado([string]$Texto) {
    $estado = @{ Politica = ''; Activo = ''; Perfiles = @{} }
    foreach ($linea in $Texto -split '\r?\n') {
        if ($linea -match '^Política: (.*)$') { $estado.Politica = $Matches[1].Trim() }
        # Without an active profile the line is a sentence, with no parentheses.
        elseif ($linea -match '^Activo: (\S+) \(') { $estado.Activo = $Matches[1] }
        # The label is free text: the fields are looked for after it.
        elseif ($linea -match '^perfil (\S+) tipo=(\S+) etiqueta=".*" (.*)$') {
            $id, $tipo, $campos = $Matches[1], $Matches[2], $Matches[3]
            $puerto = if ($campos -match '\bpuerto=(\d+)') { [int]$Matches[1] } else { 0 }
            $estado.Perfiles[$id] = @{ Tipo = $tipo; Token = $campos -match '(?:^| )token=si(?: |$)'; Puerto = $puerto }
        }
    }
    return $estado
}

# Builds main from a new clone, so the person's repository stays on its branch,
# next to the installed binary. Replace swaps them in one call, keeps the old one
# and works while another session runs it.
function Get-ComandoInstalar([string]$Ruta) {
    $sello = [datetime]::Now.ToString('yyyyMMdd-HHmmss')
    $clon = ConvertTo-Literal ([IO.Path]::Combine([IO.Path]::GetTempPath(), "claude2kiro-$sello"))
    $final = ConvertTo-Literal $Ruta
    $nuevo = ConvertTo-Literal "$Ruta.nuevo"
    $poner = "[IO.File]::Move($nuevo, $final)"
    if ([IO.File]::Exists($Ruta)) { $poner = "[IO.File]::Replace($nuevo, $final, $(ConvertTo-Literal "$Ruta.anterior-$sello"))" }
    return "git clone --branch main https://github.com/sgeraldes/claude2kiro.git $clon && go -C $clon build -ldflags `"-X github.com/sgeraldes/claude2kiro/internal/tui/menu.Version=`$((git -C $clon describe --tags --always).TrimStart('v'))`" -o $nuevo . && $poner"
}

function Get-ComandoEstado($Entorno) {
    return "& $(ConvertTo-Literal $Entorno.Selector) --status"
}

function Get-ComandoVuelta($Entorno, [string]$Perfil) {
    return "& $(ConvertTo-Literal $Entorno.Selector) --switch $(ConvertTo-Literal $Perfil)"
}

# Step 1. It changes nothing; Problemas is empty when the measurement can start.
function Test-Preparacion($Entorno, [string]$PerfilKiro, [string]$PerfilVuelta, [string]$Salida) {
    $problemas = [Collections.Generic.List[string]]::new()
    $r = @{ Problemas = $problemas; Texto = ''; Activo = ''; PerfilVuelta = $PerfilVuelta; VersionProxy = '' }
    $instalar = 'Este comando lo compila en una carpeta temporal nueva, lo instala y conserva el de antes. Necesita git y go:'
    if ($Entorno.VersionPowerShell.Major -lt 7) {
        $problemas.Add("Esta consola es PowerShell $($Entorno.VersionPowerShell) y hace falta la 7. Abrí una con el comando pwsh y corré el script ahí.")
        return $r
    }
    if (-not [IO.File]::Exists($Entorno.Proxy)) {
        $problemas.Add("No se encontró claude2kiro-proxy.exe. Se buscó donde lo busca el selector: la variable CLAUDE2KIRO_EXE, la carpeta de $($Entorno.Proxy) y el PATH. $instalar`n$(Get-ComandoInstalar $Entorno.Proxy)")
    }
    else {
        $info = & $Entorno.InfoProxy $Entorno
        $r.VersionProxy = $info.Version
        if ($info['Vencido']) {
            $problemas.Add("No se sabe si el proxy que usaría el selector registra las cabeceras de los pedidos. $($info.Falla) Se revisó $($Entorno.Proxy). Volvé a correr este script: la primera vez, el antivirus puede demorar a un programa.")
        }
        elseif ($info['Falla']) {
            $problemas.Add("$($info.Falla). Se revisó $($Entorno.Proxy). Si al volver a correr este script pasa lo mismo, hay que instalarlo de nuevo. $instalar`n$(Get-ComandoInstalar $Entorno.Proxy)")
        }
        elseif (-not $info.Registra) {
            $version = if ($info.Version) { "versión $($info.Version)" } else { 'no se pudo leer su versión' }
            $problemas.Add("El proxy que usaría el selector no registra las cabeceras de los pedidos. Se revisó $($Entorno.Proxy) ($version). Hay que instalar el de main. $instalar`n$(Get-ComandoInstalar $Entorno.Proxy)")
        }
    }
    if ([IO.File]::Exists($Salida) -or ([IO.Directory]::Exists($Salida) -and [IO.Directory]::GetFiles($Salida).Count)) {
        $problemas.Add("La carpeta de salida $Salida ya tiene archivos. Elegí otra con -Salida.")
    }
    if (-not [IO.File]::Exists($Entorno.Selector)) {
        $problemas.Add("No está el selector de perfiles en $($Entorno.Selector). Instalalo con install.cmd, en el repositorio claude-perfil.")
        return $r
    }

    $salidaEstado = & $Entorno.Estado $Entorno
    $r.Texto = $salidaEstado.Texto
    if ($salidaEstado.Codigo -ne 0) {
        $problemas.Add("El selector no pudo dar su estado (código $($salidaEstado.Codigo)): $($salidaEstado.Texto). Abrí el selector y corregí lo que marque.")
        return $r
    }
    $estado = ConvertFrom-Estado $salidaEstado.Texto
    $r.Activo = $estado.Activo
    if ($estado.Politica -ne 'ninguna') {
        $problemas.Add("Hay una política de equipo para Claude Desktop ($($estado.Politica)). Con ella el perfil no cambia el modo. Quien administra la máquina la tiene que quitar de SOFTWARE\Policies\Claude.")
    }
    if (-not $estado.Perfiles.ContainsKey($PerfilKiro)) {
        $problemas.Add("No existe el perfil $PerfilKiro. Los que hay son: $(@($estado.Perfiles.Keys | Sort-Object) -join ', '). Elegí uno con -PerfilKiro.")
    }
    elseif ($estado.Perfiles[$PerfilKiro].Tipo -ne 'kiro') {
        $problemas.Add("El perfil $PerfilKiro no es de Kiro. Elegí uno de Kiro con -PerfilKiro.")
    }
    elseif (-not $estado.Perfiles[$PerfilKiro].Token) {
        $problemas.Add("El perfil $PerfilKiro no tiene token de Kiro. Iniciá sesión con claude2kiro login y volvé a correr el script.")
    }
    # The selector uses a proxy that already answers on the profile's port.
    if ($estado.Perfiles.ContainsKey($PerfilKiro) -and $estado.Perfiles[$PerfilKiro].Puerto) {
        $puerto = $estado.Perfiles[$PerfilKiro].Puerto
        Write-Host "Revisando el puerto $puerto. Puede demorar hasta 8 s."
        if ((& $Entorno.ProxyDelPuerto $Entorno $puerto) -eq 'no registra') {
            $problemas.Add("En el puerto $puerto ya hay un proxy que no registra las cabeceras de los pedidos, u otro programa, y el selector usaría ese. Lo tiene que detener quien lo inició: este script no detiene procesos. Después volvé a correrlo.")
        }
    }
    if (-not $r.PerfilVuelta) { $r.PerfilVuelta = $estado.Activo }
    if (-not $r.PerfilVuelta) {
        $problemas.Add('El selector no informa un perfil activo, así que no hay a cuál volver. Indicalo con -PerfilVuelta.')
    }
    elseif (-not $estado.Perfiles.ContainsKey($r.PerfilVuelta)) {
        $problemas.Add("No existe el perfil de vuelta $($r.PerfilVuelta). Los que hay son: $(@($estado.Perfiles.Keys | Sort-Object) -join ', '). Elegí uno con -PerfilVuelta.")
    }
    return $r
}

# Steps 2, 6 and 8. Returns $false only when the person gives up, which only the
# return to the previous profile offers.
function Wait-DesktopCerrado($Entorno, [switch]$SePuedeAbandonar) {
    $antes = -1
    while ($true) {
        $quedan = [int](& $Entorno.Contar $Entorno)
        if ($quedan -eq 0) {
            if ($antes -ge 0) { Write-Host 'Claude Desktop está cerrado.' }
            $sinRuta = [int](& $Entorno.SinRuta $Entorno)
            if ($sinRuta) {
                Write-Host "No se pudo leer la ruta de $sinRuta procesos claude, así que alguno puede ser Claude Desktop. El selector los cuenta como abiertos y no cambia de perfil." -ForegroundColor Yellow
            }
            return $true
        }
        if ($antes -lt 0) {
            Write-Host ''
            Write-Host 'Cerrá Claude Desktop: clic derecho en su ícono de la bandeja, junto al reloj, y Quit.' -ForegroundColor Cyan
            if ($SePuedeAbandonar) { Write-Host 'Para dejar de esperar, apretá Q.' }
        }
        if ($quedan -ne $antes) {
            Write-Host "Esperando. Procesos de Claude Desktop abiertos: $quedan"
            $antes = $quedan
        }
        if ($SePuedeAbandonar -and (& $Entorno.Abandona $Entorno)) { return $false }
        & $Entorno.Esperar $Entorno
    }
}

# Waits for a --switch that Ctrl+C left running. $false: it did not end.
function Wait-EnCurso($Entorno) {
    if (-not $Entorno.EnCurso) { return $true }
    Write-Host 'El selector sigue cambiando el perfil. Hay que esperar a que termine.'
    if (-not (Wait-Programa $Entorno.EnCurso 'El selector' $Entorno.PlazoCambiar)) { return $false }
    $Entorno.EnCurso = $null
    return $true
}

# A --switch that did not end can still change things, so another one is not
# started on top of it.
function Show-CambioSinTerminar($Entorno, [string]$Perfil) {
    Write-Host ''
    Write-Host 'El selector no terminó de cambiar el perfil y este script no lo detuvo.' -ForegroundColor Red
    Write-Host 'El perfil activo puede ser el de antes o el nuevo, o estar a medio cambiar. No abras Claude Desktop todavía.' -ForegroundColor Red
    Write-Host 'Cuando el selector termine, este comando dice en qué quedó:' -ForegroundColor Red
    Write-Host (Get-ComandoEstado $Entorno) -ForegroundColor Red
    Write-Host "Si el perfil activo no es $Perfil, este vuelve a él:" -ForegroundColor Red
    Write-Host (Get-ComandoVuelta $Entorno $Perfil) -ForegroundColor Red
}

# Step 8. It never throws: its caller is a finally block.
function Restore-Perfil($Entorno, [string]$Perfil) {
    $motivo = ''
    try {
        & $Entorno.CtrlCComoTecla $Entorno $true
        if (Wait-DesktopCerrado $Entorno -SePuedeAbandonar) {
            Write-Host "Volviendo al perfil $Perfil. Ctrl+C no corta este paso: si se cortara, el perfil podría quedar a medio cambiar."
            $r = & $Entorno.Cambiar $Entorno $Perfil
            if ($r['Vencido']) {
                Show-CambioSinTerminar $Entorno $Perfil
                return $false
            }
            if ($r.Codigo -eq $NoInicio) { $motivo = $r.Texto }
            elseif ($r.Codigo -ne 0) { $motivo = "El selector terminó con código $($r.Codigo): $($r.Texto)" }
        }
        else { $motivo = 'Se dejó de esperar a que Claude Desktop se cierre.' }
    }
    catch { $motivo = "$_" }
    finally {
        try { & $Entorno.CtrlCComoTecla $Entorno $false }
        catch { Write-Host "No se pudo dejar Ctrl+C como estaba en esta consola: $_" -ForegroundColor Yellow }
    }
    if ($motivo) {
        Write-Host ''
        Write-Host "No se pudo volver al perfil $Perfil. $motivo" -ForegroundColor Red
        Write-Host 'Cerrá Claude Desktop con Quit y corré este comando:' -ForegroundColor Red
        Write-Host (Get-ComandoVuelta $Entorno $Perfil) -ForegroundColor Red
        return $false
    }
    try { & $Entorno.Abrir $Entorno }
    catch { Write-Host "El perfil ya es $Perfil, pero Claude Desktop no se abrió ($_). Abrilo desde el menú Inicio." -ForegroundColor Yellow }
    return $true
}

# ---------------------------------------------------------------------------
# Step 5: the checks.

function Read-Comprobacion($Entorno, [string]$Id, [string]$Que, [int]$Numero, [int]$Total) {
    Write-Host ''
    Write-Host "[$Numero de $Total] $Id" -ForegroundColor Cyan
    Write-Host $Que
    while ($true) {
        $letra = & $Entorno.Leer $Entorno 's = funciona, n = no funciona, p = parcial, x = no se pudo probar'
        if ($null -eq $letra) { throw 'No se pueden leer respuestas en esta consola.' }
        $letra = "$letra".Trim().ToLowerInvariant()
        if ($Respuestas.ContainsKey($letra)) { break }
        Write-Host 'Respondé con s, n, p o x.' -ForegroundColor Yellow
    }
    $nota = & $Entorno.Leer $Entorno 'Nota (Enter para seguir sin nota)'
    return @{ Id = $Id; Que = $Que; Respuesta = $Respuestas[$letra]; Nota = "$nota".Trim() }
}

# ---------------------------------------------------------------------------
# Steps 4 and 7: what the logs grew.

# Other processes write, rename and delete these files meanwhile.
function Open-Compartido([string]$Ruta) {
    return [IO.FileStream]::new($Ruta, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]'ReadWrite, Delete')
}

function Get-Largo([string]$Ruta) {
    if ([IO.File]::Exists($Ruta)) { return [IO.FileInfo]::new($Ruta).Length }
    return [long]0
}

# The first bytes of a log identify it after a rename.
function Get-Cabeza([string]$Ruta, [long]$Bytes) {
    if (-not [IO.File]::Exists($Ruta)) { return '' }
    $flujo = Open-Compartido $Ruta
    try {
        $datos = [byte[]]::new([int][math]::Min($Bytes, 512))
        $leidos = 0
        while ($leidos -lt $datos.Length) {
            $n = $flujo.Read($datos, $leidos, $datos.Length - $leidos)
            if ($n -le 0) { break }
            $leidos += $n
        }
        return [Convert]::ToBase64String($datos, 0, $leidos)
    }
    finally { $flujo.Dispose() }
}

function Get-NombresProxy($Entorno) {
    if (-not [IO.Directory]::Exists($Entorno.LogsProxy)) { return }
    foreach ($ruta in [IO.Directory]::GetFiles($Entorno.LogsProxy)) {
        $nombre = [IO.Path]::GetFileName($ruta)
        if ($nombre -match '^\d{4}-\d\d-\d\d(\.\d{6}\.\d{3})?\.log(\.gz)?$') { $nombre }
    }
}

function Get-Posicion($Entorno) {
    $dia = [datetime]::Now.ToString('yyyy-MM-dd')
    $largo = Get-Largo $Entorno.LogDesktop
    return @{
        Inicio          = [datetime]::Now
        Desktop         = $largo
        DesktopCabeza   = Get-Cabeza $Entorno.LogDesktop $largo
        Dia             = $dia
        Proxy           = Get-Largo ([IO.Path]::Combine($Entorno.LogsProxy, "$dia.log"))
        ProxyAnteriores = @(foreach ($n in Get-NombresProxy $Entorno) { $n -replace '\.gz$', '' })
    }
}

# A piece of a log is a file and where to start. Completo is $false when what
# came before it is known to be lost.
function New-Tramo([string]$Ruta, [long]$Desde) {
    return @{ Ruta = $Ruta; Desde = $Desde; Completo = $true }
}

function Test-Completo($Tramos, [long]$Desde) {
    if (-not @($Tramos).Count) { return $Desde -eq 0 }
    foreach ($t in $Tramos) { if (-not $t.Completo) { return $false } }
    return $true
}

# The pieces of Desktop's log since $Posicion. If main.log is no longer the
# same file, the beginning is in a sibling it was renamed to, unless Desktop has
# already overwritten it.
function Get-TramosDesktop($Entorno, $Posicion) {
    $ruta = $Entorno.LogDesktop
    if (-not [IO.File]::Exists($ruta)) { return }
    $mismo = { param($r) (Get-Largo $r) -ge $Posicion.Desktop -and (Get-Cabeza $r $Posicion.Desktop) -eq $Posicion.DesktopCabeza }
    if ($Posicion.Desktop -and (& $mismo $ruta)) { return New-Tramo $ruta $Posicion.Desktop }
    $hermanos = @(foreach ($otra in [IO.Directory]::GetFiles([IO.Path]::GetDirectoryName($ruta), 'main*.log')) {
            $info = [IO.FileInfo]::new($otra)
            if ($info.Name -match '^main(\.?(old|\d+))\.log$' -and $info.LastWriteTime -ge $Posicion.Inicio) { $info }
        })
    $tramos = @(
        foreach ($info in $hermanos | Sort-Object LastWriteTime) { New-Tramo $info.FullName 0 }
        New-Tramo $ruta 0
    )
    if ($Posicion.Desktop) {
        if (& $mismo $tramos[0].Ruta) { $tramos[0].Desde = $Posicion.Desktop } else { $tramos[0].Completo = $false }
    }
    return $tramos
}

# The pieces of the proxy's log since $Posicion, in order. The proxy renames the
# file of the day to <day>.<time>.log when it grows too much, starts another one
# at midnight, and compresses the ones it no longer writes. The first file of the
# starting day that was not there before is the one that was being written.
function Get-TramosProxy($Entorno, $Posicion) {
    $archivos = @{}
    foreach ($nombre in @(Get-NombresProxy $Entorno)) {
        $base = $nombre -replace '\.gz$', ''
        $dia = $base.Substring(0, 10)
        $girado = $base -ne "$dia.log"
        if ($dia -lt $Posicion.Dia -or ($girado -and $Posicion.ProxyAnteriores -contains $base)) { continue }
        # "~" sorts the file still being written after the renamed ones.
        $orden = if ($girado) { $base } else { "$dia.~" }
        # A file being compressed is there twice: the plain one is complete.
        if ($archivos.ContainsKey($orden) -and $nombre -like '*.gz') { continue }
        $archivos[$orden] = @{ Dia = $dia; Ruta = [IO.Path]::Combine($Entorno.LogsProxy, $nombre) }
    }
    $ordenes = [string[]]@($archivos.Keys)
    [Array]::Sort($ordenes, [StringComparer]::Ordinal)
    $desde = $Posicion.Proxy
    foreach ($orden in $ordenes) {
        $a = $archivos[$orden]
        $delDia = $a.Dia -eq $Posicion.Dia
        $tramo = New-Tramo $a.Ruta $(if ($delDia) { $desde } else { 0 })
        # The file of the starting day is gone.
        $tramo.Completo = $delDia -or $desde -eq 0
        $tramo
        $desde = [long]0
    }
}

# Opens a piece at its start. A file shorter than that is another one.
function Open-Tramo($Tramo) {
    $entrada = Open-Compartido $Tramo.Ruta
    if ($Tramo.Ruta -like '*.gz') {
        $entrada = [IO.Compression.GZipStream]::new($entrada, [IO.Compression.CompressionMode]::Decompress)
        $tacho = [byte[]]::new(65536)
        $faltan = $Tramo.Desde
        while ($faltan -gt 0) {
            $n = $entrada.Read($tacho, 0, [int][math]::Min($faltan, $tacho.Length))
            if ($n -le 0) { break }
            $faltan -= $n
        }
        if ($faltan) { $Tramo.Completo = $false }
    }
    elseif ($entrada.Length -ge $Tramo.Desde) { $entrada.Position = $Tramo.Desde }
    else { $Tramo.Completo = $false }
    return $entrada
}

# Copies the pieces, one after the other, into one file.
function Copy-Tramos($Tramos, [string]$Destino) {
    $salidaCopia = [IO.File]::Create($Destino)
    try {
        foreach ($t in $Tramos) {
            $entrada = Open-Tramo $t
            try { $entrada.CopyTo($salidaCopia) } finally { $entrada.Dispose() }
        }
    }
    finally { $salidaCopia.Dispose() }
}

# Desktop's log can have the configuration it started with, and that has the key
# of the gateway and its headers. The rules hide too much rather than too little.
# What follows a hidden value on its line stays, and so do the quotes around it.
function Hide-Claves([string]$Texto) {
    $o = '[oculto]'
    $solo = '${antes}[oculto]'
    $puesto = '${antes}${q}[oculto]${f}'
    $nombre = '(?<![\w.-])[\w.-]*(?:key|token|secret|password|passwd|passphrase|pass|pwd|authorization|auth|credential|cookie|jwt|signature|sig|sid)s?'
    $es = '\\*["'']?\s*[:=]\s*' # what separates a name from its value
    $suelto = '[^\s,;{}\[\]()"''&]'
    $objeto = '\{(?>[^{}]+|(?<n>\{)|(?<-n>\}))*(?(n)(?!))\}'
    $valor = '(?!(?:true|false|null|undefined)\b)(?:' + (@(
            '(?<q>")(?:[^"\\\r\n]|\\.)*(?<f>")' # JSON
            '(?<q>'')(?:[^''\\\r\n]|\\.)*(?<f>'')'
            '(?<q>\\+["''])(?:(?!(?<!\\)\k<q>)[^\r\n])*(?<f>(?<!\\)\k<q>)' # JSON inside a string
            '\\*["''][^\r\n]*' # a string that was cut
            '\[[^\]]*\]'
            $objeto
            '\{[^\r\n]*' # an object that was cut
            '(?:bearer|basic)\s+[^\s,;"'']+'
            "&?$suelto+"
        ) -join '|') + ')'
    $deLista = '(?<![\w.-])(?:name|key|header)' + $es
    $elValor = '(?<![\w.-])value' + $es
    foreach ($regla in @(
            # Lists of {name, value}: the name of a header does not tell.
            @("(?<antes>$deLista[^{}]{0,300}?$elValor)$valor", $puesto),
            @("(?<antes>$elValor)$valor(?=\s*,\s*\\*[`"']?$deLista)", $puesto),
            @("(?<antes>headers$es)$objeto", $solo),
            @('(?<antes>\bcookie:\s*)[^\s=;"'']+=[^\r\n"'']*', $solo),
            @("(?<antes>$nombre$es)$valor", $puesto),
            # Without a separator: a flag, or a word that looks like a key.
            @("(?<antes>(?=-)$nombre[ \t]+)(?!-)$valor", $puesto),
            @("(?<antes>$nombre[ \t]+)(?=$suelto*\d)(?=$suelto*[a-z])$suelto{6,}", $solo),
            @('(?<=//)[^\s/"''?#]+@', "$o@"),
            @('\b(?<antes>(?:bearer|basic)\s+)[A-Za-z0-9._~+/=-]{12,}', $solo)
        )) {
        $Texto = [regex]::Replace($Texto, $regla[0], $regla[1], 'IgnoreCase')
    }
    $Texto = [regex]::Replace($Texto, '\b(?:sk-|gh[pousr]_|github_pat_|xox[a-z]-|ao[ar]A|eyJ|AKIA|ASIA)[A-Za-z0-9._~+/=:-]{8,}', $o)
    return [regex]::Replace($Texto, '(?<![\w-])(?=[\w-]*\d)(?=[\w-]*[A-Za-z])[\w-]{40,}', $o)
}

# As Copy-Tramos, without the credentials: they are never on the disk.
function Copy-TramosDesktop($Tramos, [string]$Destino) {
    $texto = [Text.StringBuilder]::new()
    foreach ($t in $Tramos) {
        $lector = [IO.StreamReader]::new((Open-Tramo $t), $Utf8)
        try { $null = $texto.Append($lector.ReadToEnd()) } finally { $lector.Dispose() }
    }
    [IO.File]::WriteAllText($Destino, (Hide-Claves $texto.ToString()), $Utf8)
}

# ---------------------------------------------------------------------------
# proxy-resumen.txt

function Add-Cuenta($Tabla, [string]$Clave) {
    if ($Tabla.ContainsKey($Clave)) { $Tabla[$Clave]++ } else { $Tabla[$Clave] = 1 }
}

function Add-Entrada($Cuenta, [string]$Entrada) {
    $cuerpo = ''
    $cabecera = $Entrada
    $corte = $Entrada.IndexOf(' | ', [StringComparison]::Ordinal)
    if ($Entrada -match '\A\[[^\]]+\] \[REQ\] ' -and $corte -ge 0) {
        $cabecera = $Entrada.Substring(0, $corte)
        $cuerpo = $Entrada.Substring($corte + 3) -replace '\A@size:\d+@', ''
    }
    $cabecera = $Utf8.GetString($Latin1.GetBytes($cabecera))

    if ($cabecera -match '\A\[[^\]]+\] \[ERR\] Requests (to the host|from the origin) .* are not allowed') {
        $Cuenta.Rechazos.Add($cabecera)
        return
    }
    # The session and the model are quoted, except in the log of an older proxy.
    # The headers are looked for only after the path: the client chose the rest.
    $citado = '"(?:[^"\\]|\\.)*"(?:… \(cut\))?'
    if ($cabecera -notmatch "\A\[[^\]]+\] \[REQ\] (?:\[(?:($citado|[^`":\]]+):)?([^`":\]]+)\] )?(?:$citado|[^`" ]*) \S+ (/\S*)(.*)\z") { return }
    $sesion = if ($Matches.ContainsKey(1)) { $Matches[1] } else { '' }
    $id = if ($Matches.ContainsKey(2)) { $Matches[2] } else { '' }
    $campos = $Matches[4]
    $ua = 'sin ua='
    Add-Cuenta $Cuenta.Rutas $Matches[3]
    foreach ($m in [regex]::Matches($campos, " (beta|origin|host|ua)=($citado)")) {
        $valor = $m.Groups[2].Value
        if ($m.Groups[1].Value -eq 'ua') { $ua = $valor }
        Add-Cuenta $Cuenta[$m.Groups[1].Value] $valor
        if ($valor.EndsWith('(cut)')) { $Cuenta.Cortados++ }
    }

    # The log keeps, of each request, what changed since the previous one of its
    # session, so "safeguards" can be in the part the line only refers to.
    if ($cuerpo -match '\A@delta prev=(\S+) shared=(\d+) tail=\d+@') {
        $previo = $Matches[1]
        $compartido = [long]$Matches[2]
        $resto = $cuerpo.Substring($Matches[0].Length)
        $base = $Cuenta.Cuerpos[$sesion]
        if ($base -and $base.Id -eq $previo) {
            $cuerpo = $base.Cuerpo.Substring(0, [int][math]::Min($compartido, $base.Cuerpo.Length)) + $resto
        }
        else {
            $Cuenta.SinBase++
            $cuerpo = $resto
        }
    }
    if ($sesion) { $Cuenta.Cuerpos[$sesion] = @{ Id = $id; Cuerpo = $cuerpo } }
    # A tool can have a parameter with that name: only the field of the request
    # counts. Inside a message the quotes are escaped.
    if ($cuerpo.Contains('"safeguards"')) {
        switch (Test-CampoSafeguards $cuerpo) {
            'si' { Add-Cuenta $Cuenta.Safeguards $ua }
            'no se sabe' { $Cuenta.SafeguardsDudosos++ }
        }
    }
}

function Test-CampoSafeguards([string]$Cuerpo) {
    try { $json = [Text.Json.JsonDocument]::Parse($Cuerpo) }
    catch { return 'no se sabe' } # only a part of the body is in the log
    try {
        if ($json.RootElement.ValueKind -eq 'Object') {
            foreach ($campo in $json.RootElement.EnumerateObject()) { if ($campo.Name -ceq 'safeguards') { return 'si' } }
        }
        return 'no'
    }
    finally { $json.Dispose() }
}

function Get-ResumenProxy([string]$Ruta) {
    $cuenta = @{
        beta = @{}; origin = @{}; host = @{}; ua = @{}; Rutas = @{}; Cuerpos = @{}
        Rechazos = [Collections.Generic.List[string]]::new()
        Safeguards = @{}; SafeguardsDudosos = 0; SinBase = 0; Cortados = 0
    }
    $lector = [IO.StreamReader]::new((Open-Compartido $Ruta), $Latin1, $false)
    try {
        $entrada = [Text.StringBuilder]::new()
        while ($null -ne ($linea = $lector.ReadLine())) {
            # A body can have line breaks: what does not start like an entry
            # belongs to the one before.
            if ($linea -match '\A\[\d{4}-\d\d-\d\d [\d:.]+\] \[[A-Z]{3}\] ') {
                if ($entrada.Length) { Add-Entrada $cuenta $entrada.ToString() }
                $null = $entrada.Clear()
            }
            elseif ($entrada.Length) { $null = $entrada.Append("`n") }
            $null = $entrada.Append($linea)
        }
        if ($entrada.Length) { Add-Entrada $cuenta $entrada.ToString() }
    }
    finally { $lector.Dispose() }

    $pedidos = 0
    foreach ($n in $cuenta.Rutas.Values) { $pedidos += $n }
    $lineas = [Collections.Generic.List[string]]::new()
    $lineas.Add('El log es de todos los proxies de esta máquina: el valor de ua= dice qué programa hizo cada pedido.')
    $lineas.Add('')
    $lineas.Add("Pedidos: $pedidos")
    foreach ($ruta in @($cuenta.Rutas.Keys | Sort-Object)) { $lineas.Add("  $($cuenta.Rutas[$ruta])  $ruta") }
    if ($pedidos -and -not ($cuenta.beta.Count + $cuenta.origin.Count + $cuenta.host.Count + $cuenta.ua.Count)) {
        $lineas.Add('Ningún pedido trae beta=, origin=, host= ni ua=: ese proxy es anterior a la versión que los registra. Actualizalo y repetí la medición.')
    }
    foreach ($campo in 'beta', 'origin', 'host', 'ua') {
        $lineas.Add('')
        $lineas.Add("Valores de $campo=: $($cuenta[$campo].Count)")
        foreach ($par in @($cuenta[$campo].GetEnumerator() | Sort-Object @{ Expression = 'Value'; Descending = $true }, Key)) {
            $lineas.Add("  $($par.Value)  $($par.Key)")
        }
    }
    if ($cuenta.Cortados) {
        $lineas.Add('')
        $lineas.Add("Valores recortados por el proxy: $($cuenta.Cortados). Los marca (cut).")
    }
    $lineas.Add('')
    $lineas.Add("Pedidos rechazados por guardLocal: $($cuenta.Rechazos.Count)")
    foreach ($r in $cuenta.Rechazos) { $lineas.Add("  $r") }
    $lineas.Add('')
    $con = 0
    foreach ($n in $cuenta.Safeguards.Values) { $con += $n }
    $lineas.Add("Pedidos con el campo `"safeguards`": $con")
    foreach ($ua in @($cuenta.Safeguards.Keys | Sort-Object)) { $lineas.Add("  $($cuenta.Safeguards[$ua])  $ua") }
    if ($cuenta.SafeguardsDudosos) {
        $lineas.Add("Pedidos que nombran `"safeguards`" y no se pudieron leer enteros: $($cuenta.SafeguardsDudosos). Hay que mirarlos en proxy.log.")
    }
    if ($cuenta.SinBase) {
        $lineas.Add("Pedidos que siguen a uno anterior a la medición: $($cuenta.SinBase). De ellos se revisó solo la parte nueva.")
    }
    return ($lineas -join "`n") + "`n"
}

# ---------------------------------------------------------------------------
# Step 7

function ConvertTo-Celda([string]$Texto) {
    return ($Texto -replace '\|', '\|') -replace '\s*[\r\n]+\s*', ' '
}

function Get-Resultado($Medicion) {
    $sin = 'no se pudo leer'
    $l = [Collections.Generic.List[string]]::new()
    $l.Add($AvisoPrivado)
    $l.Add('')
    $l.Add('# Medición de Claude Desktop en modo gateway')
    $l.Add('')
    if (-not $Medicion.Completa) {
        $l.Add('La medición se interrumpió. La tabla tiene las comprobaciones que se llegaron a responder.')
        $l.Add('')
    }
    foreach ($a in $Medicion.Avisos) {
        $l.Add($a)
        $l.Add('')
    }
    $l.Add('| Dato | Valor |')
    $l.Add('|---|---|')
    $l.Add("| Versión de Desktop | $(if ($Medicion.VersionDesktop) { $Medicion.VersionDesktop } else { $sin }) |")
    $l.Add("| Versión del proxy | $(if ($Medicion.VersionProxy) { $Medicion.VersionProxy } else { $sin }) |")
    $l.Add("| Perfil usado | $($Medicion.Perfil) |")
    $l.Add("| Inicio | $($Medicion.Posicion.Inicio.ToString('yyyy-MM-dd HH:mm:ss')) |")
    $l.Add("| Fin | $($Medicion.Fin.ToString('yyyy-MM-dd HH:mm:ss')) |")
    $l.Add('')
    $l.Add('| Id | Qué hacer en Desktop | Respuesta | Nota |')
    $l.Add('|---|---|---|---|')
    foreach ($c in $Medicion.Comprobaciones) {
        $l.Add("| $($c.Id) | $(ConvertTo-Celda $c.Que) | $($c.Respuesta) | $(ConvertTo-Celda $c.Nota) |")
    }
    return ($l -join "`n") + "`n"
}

function Save-Medicion($Entorno, $Medicion, [string]$Salida) {
    $ruta = @{}
    foreach ($n in 'resultado.md', 'desktop-main.log', 'desktop-custom3p.txt', 'proxy.log', 'proxy-resumen.txt', 'status-antes.txt', 'status-despues.txt') {
        $ruta[$n] = [IO.Path]::Combine($Salida, $n)
    }
    # The answers go first: they are the only thing that cannot be read again.
    $Medicion.VersionProxy = (& $Entorno.InfoProxy $Entorno).Version
    [IO.File]::WriteAllText($ruta['resultado.md'], (Get-Resultado $Medicion), $Utf8)
    [IO.File]::WriteAllText($ruta['status-antes.txt'], $Medicion.EstadoAntes + "`n", $Utf8)
    [IO.File]::WriteAllText($ruta['status-despues.txt'], $Medicion.EstadoDespues + "`n", $Utf8)

    $tramos = @(Get-TramosDesktop $Entorno $Medicion.Posicion)
    Copy-TramosDesktop $tramos $ruta['desktop-main.log']
    if (-not (Test-Completo $tramos $Medicion.Posicion.Desktop)) {
        $Medicion.Avisos.Add('Falta el principio de `desktop-main.log`: Claude Desktop reemplazó su log más de una vez durante la medición.')
    }
    $propias = [Collections.Generic.List[string]]::new()
    foreach ($linea in [IO.File]::ReadLines($ruta['desktop-main.log'])) {
        if ($linea.Contains('[custom-3p]') -or $linea.Contains('[managedConfig]')) { $propias.Add($linea) }
    }
    [IO.File]::WriteAllLines($ruta['desktop-custom3p.txt'], $propias, $Utf8)

    $tramos = @(Get-TramosProxy $Entorno $Medicion.Posicion)
    Copy-Tramos $tramos $ruta['proxy.log']
    if (-not (Test-Completo $tramos $Medicion.Posicion.Proxy)) {
        $Medicion.Avisos.Add('Falta el principio de `proxy.log`: el archivo en el que escribía el proxy al empezar ya no está.')
    }
    [IO.File]::WriteAllText($ruta['proxy-resumen.txt'], (Get-ResumenProxy $ruta['proxy.log']), $Utf8)
    if ($Medicion.Avisos.Count) { [IO.File]::WriteAllText($ruta['resultado.md'], (Get-Resultado $Medicion), $Utf8) }
}

# ---------------------------------------------------------------------------

# Runs the measurement and returns the exit code: 0 when everything went well.
function Invoke-Medicion($Entorno, [string]$PerfilKiro, [string]$PerfilVuelta, [string]$Salida, [bool]$SoloVerificar) {
    Write-Host 'Verificando.'
    $v = Test-Preparacion $Entorno $PerfilKiro $PerfilVuelta $Salida
    if ($v.Problemas.Count) {
        Write-Host 'No se puede medir todavía. No se cambió nada.' -ForegroundColor Red
        foreach ($p in $v.Problemas) { Write-Host "- $p" -ForegroundColor Red }
        return 1
    }
    Write-Host "Todo listo. Perfil a medir: $PerfilKiro. Perfil de vuelta: $($v.PerfilVuelta)."
    Write-Host "Proxy revisado: $($Entorno.Proxy), versión $($v.VersionProxy)."
    if ($SoloVerificar) {
        Write-Host 'Solo se verificó: no se cambió nada.'
        return 0
    }

    $null = Wait-DesktopCerrado $Entorno

    $medicion = @{
        Perfil = $PerfilKiro; EstadoAntes = $v.Texto; EstadoDespues = ''; VersionDesktop = ''; VersionProxy = ''
        Comprobaciones = [Collections.Generic.List[object]]::new(); Posicion = $null; Fin = $null; Completa = $false
        Avisos = [Collections.Generic.List[string]]::new()
    }
    $codigo = 0
    $cambio = 'en duda' # until the selector answers
    $guardado = $false
    try {
        Write-Host 'Si esta consola se cierra, volvé al perfil de antes con Claude Desktop cerrado y este comando:'
        Write-Host (Get-ComandoVuelta $Entorno $v.PerfilVuelta)
        Write-Host "Cambiando al perfil $PerfilKiro."
        $r = & $Entorno.Cambiar $Entorno $PerfilKiro
        if ($r['Vencido']) {
            Write-Host $r.Texto -ForegroundColor Red
            $cambio = 'sin terminar'
        }
        elseif ($r.Codigo -eq $NoInicio) {
            Write-Host $r.Texto -ForegroundColor Red
            Write-Host $SinCambios
            $cambio = 'no'
            $codigo = 1
        }
        elseif ($r.Codigo -ne 0) {
            Write-Host "El selector no pudo cambiar de perfil (código $($r.Codigo)):" -ForegroundColor Red
            Write-Host $r.Texto -ForegroundColor Red
            $codigo = 1
        }
        else {
            $cambio = 'si'
            $null = [IO.Directory]::CreateDirectory($Salida)
            $medicion.Posicion = Get-Posicion $Entorno
            Write-Host 'Abriendo Claude Desktop.'
            & $Entorno.Abrir $Entorno

            $numero = 0
            foreach ($c in $Comprobaciones) {
                $numero++
                $medicion.Comprobaciones.Add((Read-Comprobacion $Entorno $c[0] $c[1] $numero $Comprobaciones.Count))
                if (-not $medicion.VersionDesktop) { $medicion.VersionDesktop = & $Entorno.VersionDesktop $Entorno }
            }
            Write-Host ''
            Write-Host 'Comprobaciones completas.'
            $null = Wait-DesktopCerrado $Entorno

            $medicion.Completa = $true
            $medicion.Fin = [datetime]::Now
            $medicion.EstadoDespues = (& $Entorno.Estado $Entorno).Texto
            Write-Host 'Guardando los resultados.'
            Save-Medicion $Entorno $medicion $Salida
            $guardado = $true
        }
    }
    finally {
        if ($cambio -eq 'en duda' -and -not (Wait-EnCurso $Entorno)) { $cambio = 'sin terminar' }
        if ($cambio -eq 'sin terminar') {
            Show-CambioSinTerminar $Entorno $v.PerfilVuelta
            $codigo = 1
        }
        elseif ($cambio -eq 'en duda') {
            # The selector failed or was interrupted: its state says whether the
            # profile is still the one it was.
            $despues = $null
            try { $despues = & $Entorno.Estado $Entorno }
            catch { Write-Host "No se pudo leer el perfil activo: $_" -ForegroundColor Yellow }
            if ($despues -and $despues.Codigo -eq 0 -and (ConvertFrom-Estado $despues.Texto).Activo -eq $v.Activo) {
                $cambio = 'no'
                Write-Host $SinCambios
            }
        }
        if ($cambio -notin 'no', 'sin terminar') {
            if ($medicion.Posicion -and -not $guardado -and -not $medicion.EstadoDespues) {
                $medicion.Fin = [datetime]::Now
                try { $medicion.EstadoDespues = (& $Entorno.Estado $Entorno).Texto }
                catch { Write-Host "No se pudo leer el estado del selector: $_" -ForegroundColor Yellow }
            }
            if (-not (Restore-Perfil $Entorno $v.PerfilVuelta)) { $codigo = 1 }
            if ($medicion.Posicion -and -not $guardado) {
                try {
                    Save-Medicion $Entorno $medicion $Salida
                    $guardado = $true
                }
                catch { Write-Host "No se pudieron guardar todos los resultados: $_" -ForegroundColor Red }
            }
            if ($guardado) {
                Write-Host "Resultados en $Salida"
                Write-Host $AvisoPrivado -ForegroundColor Yellow
            }
        }
    }
    return $codigo
}

# Loaded by the tests with ". medir-desktop-gateway.ps1": only the functions.
if ($MyInvocation.InvocationName -eq '.') { return }

$sello = [datetime]::Now.ToString('yyyy-MM-dd-HHmm')
if ($Simulado) {
    if (-not $Salida) { $Salida = [IO.Path]::Combine([IO.Path]::GetTempPath(), "medicion-simulada-$sello-$PID") }
}
elseif (-not $Salida) { $Salida = [IO.Path]::Combine($env:USERPROFILE, ".claude2kiro\mediciones\$sello") }
$Salida = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Salida)

try {
    if ($Simulado) {
        Write-Host 'Simulación: el selector, Claude Desktop y las respuestas son de mentira.'
        $entorno = New-EntornoSimulado ([IO.Path]::Combine($Salida, 'simulado'))
    }
    else { $entorno = New-EntornoReal }
    $codigo = Invoke-Medicion $entorno $PerfilKiro $PerfilVuelta $Salida $SoloVerificar.IsPresent
}
catch {
    Write-Host "La medición se detuvo: $_" -ForegroundColor Red
    $codigo = 1
}
exit $codigo
