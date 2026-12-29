# Tests of medir-desktop-gateway.ps1. Run with: pwsh -NoProfile -File scripts/medir-desktop-gateway.Tests.ps1
# It ends with code 1 when a test fails. It uses the simulated selector and
# Desktop, and folders of its own under the temp folder.

Set-StrictMode -Version 3.0
$ErrorActionPreference = 'Stop'

$script = [IO.Path]::Combine($PSScriptRoot, 'medir-desktop-gateway.ps1')
. $script

$raiz = [IO.Path]::Combine([IO.Path]::GetTempPath(), 'medir-desktop-pruebas-' + [guid]::NewGuid().ToString('N'))
$siete = 'desktop-custom3p.txt', 'desktop-main.log', 'proxy-resumen.txt', 'proxy.log', 'resultado.md', 'status-antes.txt', 'status-despues.txt'
$carpetas = [Collections.Generic.List[string]]::new()
$escritos = [Collections.Generic.List[string]]::new()
$fallas = 0

function Assert-Igual($Obtenido, $Esperado, [string]$Que) {
    if ("$Obtenido" -cne "$Esperado") { throw "$Que`n  obtenido: $Obtenido`n  esperado: $Esperado" }
}

function Assert-Contiene([string]$Texto, [string]$Parte, [string]$Que) {
    if (-not $Texto.Contains($Parte)) { throw "$Que`n  falta: $Parte`n  en: $Texto" }
}

function Test-Caso([string]$Nombre, [scriptblock]$Cuerpo) {
    try {
        & $Cuerpo
        Write-Host "ok     $Nombre"
    }
    catch {
        $script:fallas++
        Write-Host "FALLA  $Nombre`n  $_`n  $($_.ScriptStackTrace)" -ForegroundColor Red
    }
}

# A new output folder with its simulated machine.
function New-Caso([string]$Nombre) {
    $salida = [IO.Path]::Combine($raiz, $Nombre)
    $carpetas.Add($salida)
    return @{ Salida = $salida; Entorno = New-EntornoSimulado ([IO.Path]::Combine($salida, 'simulado')) }
}

# What PowerShell would run: the words of each command, or the arguments of each
# method, quotes removed. It fails unless it is a single statement.
function Get-Palabras([string]$Comando) {
    $errores = $null
    $arbol = [Management.Automation.Language.Parser]::ParseInput($Comando, [ref]$null, [ref]$errores)
    Assert-Igual $errores.Count 0 $Comando
    Assert-Igual $arbol.EndBlock.Statements.Count 1 "instrucciones de $Comando"
    $partes = $arbol.FindAll({ param($n) $n -is [Management.Automation.Language.CommandAst] -or $n -is [Management.Automation.Language.InvokeMemberExpressionAst] }, $false)
    foreach ($parte in $partes) {
        $hijos = if ($parte -is [Management.Automation.Language.CommandAst]) { $parte.CommandElements } else { @($parte.Member) + @($parte.Arguments) }
        , @($hijos | ForEach-Object { if ($_ -is [Management.Automation.Language.StringConstantExpressionAst]) { $_.Value } else { $_.Extent.Text } })
    }
}

function Write-Prueba([string]$Ruta, [string]$Texto) {
    $escritos.Add($Ruta)
    [IO.File]::WriteAllText($Ruta, $Texto, $Utf8)
}

function Write-Gzip([string]$Ruta, [string]$Texto) {
    $escritos.Add($Ruta)
    $gz = [IO.Compression.GZipStream]::new([IO.File]::Create($Ruta), [IO.Compression.CompressionMode]::Compress)
    try { $gz.Write($Utf8.GetBytes($Texto)) } finally { $gz.Dispose() }
}

function Get-Salidas($Caso) {
    if (-not [IO.Directory]::Exists($Caso.Salida)) { return '' }
    return @([IO.Directory]::GetFiles($Caso.Salida) | ForEach-Object { [IO.Path]::GetFileName($_) } | Sort-Object) -join ' '
}

# Runs the measurement in another runspace, where what it shows can be read and
# where it can be stopped as Ctrl+C does.
function Start-Medicion($Caso) {
    $ps = [powershell]::Create()
    # Loading the script sets its parameters, $Salida among them.
    $null = $ps.AddScript('param($ruta, $e, $destino) . $ruta; Invoke-Medicion $e "kiro-default" "" $destino $false')
    $null = $ps.AddArgument($script).AddArgument($Caso.Entorno).AddArgument($Caso.Salida)
    return @{ PS = $ps; Espera = $ps.BeginInvoke() }
}

function Get-Mostrado($Corrida) {
    return @($Corrida.PS.Streams.Information | ForEach-Object { "$_" }) -join "`n"
}

$null = [IO.Directory]::CreateDirectory($raiz)
try {
    Test-Caso 'lee la salida de --status' {
        $e = ConvertFrom-Estado (@(
                'Modo: 1p', 'Política: ninguna', 'Activo: trabajo (DFX5 Team)', 'Sesiones: trabajo', 'Desktop: abierto'
                'perfil trabajo tipo=claude etiqueta="DFX5 Team" sesiones=1545 cookie=no elegible=no'
                'perfil kiro-default tipo=kiro etiqueta="Kiro token=si" identidad=default puerto=8080 token=no proxy=sin-respuesta elegible=no'
                'perfil kiro-kiro2 tipo=kiro etiqueta="Kiro (2)" identidad=kiro2 puerto=8081 token=si proxy=sin-respuesta elegible=no'
            ) -join "`r`n")
        Assert-Igual $e.Politica 'ninguna' 'política'
        Assert-Igual $e.Activo 'trabajo' 'activo'
        Assert-Igual $e.Perfiles.Count 3 'perfiles'
        Assert-Igual $e.Perfiles['trabajo'].Tipo 'claude' 'tipo'
        Assert-Igual $e.Perfiles['kiro-default'].Token $false 'token en la etiqueta'
        Assert-Igual $e.Perfiles['kiro-kiro2'].Token $true 'token'
        Assert-Igual "$($e.Perfiles['kiro-kiro2'].Puerto) $($e.Perfiles['trabajo'].Puerto)" '8081 0' 'puerto'
        Assert-Igual (ConvertFrom-Estado 'Activo: sesiones en varios perfiles').Activo '' 'sin perfil activo'
    }

    Test-Caso 'la verificación que falla dice qué pasa y no cambia nada' {
        $casos = @(
            @('politica', { param($c) $c.Entorno.Politica = 'fija' }, 'kiro-default', '', 'política de equipo'),
            @('token', { param($c) $c.Entorno.Token = 'no' }, 'kiro-default', '', 'claude2kiro login'),
            @('sin-perfil', { param($c) }, 'kiro-otro', '', 'No existe el perfil kiro-otro'),
            @('no-kiro', { param($c) }, 'trabajo', '', 'no es de Kiro'),
            @('sin-vuelta', { param($c) }, 'kiro-default', 'otro', 'No existe el perfil de vuelta otro'),
            @('sin-selector', { param($c) $c.Entorno.Selector += '.no' }, 'kiro-default', '', 'install.cmd'),
            @('sin-proxy', { param($c) $c.Entorno.Proxy += '.no' }, 'kiro-default', '', 'No se encontró claude2kiro-proxy.exe'),
            @('proxy-viejo', { param($c) $c.Entorno.Registra = $false }, 'kiro-default', '', 'git clone'),
            @('puerto-viejo', { param($c) $c.Entorno.EnElPuerto = 'no registra' }, 'kiro-default', '', 'En el puerto 8080'),
            @('ps5', { param($c) $c.Entorno.VersionPowerShell = [version]'5.1' }, 'kiro-default', '', 'pwsh'),
            @('estado', { param($c) $c.Entorno.Estado = { param($e) @{ Codigo = 2; Texto = 'roto' } } }, 'kiro-default', '', 'roto')
        )
        foreach ($t in $casos) {
            $c = New-Caso "verificar-$($t[0])"
            & $t[1] $c
            $v = Test-Preparacion $c.Entorno $t[2] $t[3] $c.Salida
            Assert-Igual $v.Problemas.Count 1 "$($t[0]): problemas"
            Assert-Contiene $v.Problemas[0] $t[4] $t[0]
            Assert-Igual (Invoke-Medicion $c.Entorno $t[2] $t[3] $c.Salida $false) 1 "$($t[0]): código"
            Assert-Igual "$($c.Entorno.Cambios.Count) $($c.Entorno.Aperturas) $($c.Entorno.Abiertos)" '0 0 2' "$($t[0]): cambios"
            Assert-Igual (Get-Salidas $c) '' "$($t[0]): archivos"
        }
    }

    Test-Caso 'el proxy instalado y el que ya corre se revisan por separado' {
        $c = New-Caso 'dos-viejos'
        $c.Entorno.Registra = $false
        $c.Entorno.EnElPuerto = 'no registra'
        $v = Test-Preparacion $c.Entorno 'kiro-default' '' $c.Salida
        Assert-Igual $v.Problemas.Count 2 'problemas'
        Assert-Contiene $v.Problemas[0] $c.Entorno.Proxy 'binario'
        Assert-Contiene $v.Problemas[0] 'el de main' 'de dónde sale el nuevo'
        Assert-Contiene $v.Problemas[1] 'este script no detiene procesos' 'puerto'
        Assert-Igual ($c.Entorno.PuertosVistos -join ' ') '8080' 'puerto del perfil'
        $c.Entorno.Registra = $true
        $c.Entorno.EnElPuerto = 'registra'
        Assert-Igual (Test-Preparacion $c.Entorno 'kiro-default' '' $c.Salida).Problemas.Count 0 'uno nuevo que ya corre'
    }

    # A server of one answer, in another runspace: the client waits for it.
    Test-Caso 'reconoce por /health qué proxy hay en un puerto' {
        foreach ($t in @(
                @('registra', "HTTP/1.1 200 OK`r`nX-Claude2Kiro-Capabilities: otra, request-log-headers`r`n"),
                @('no registra', "HTTP/1.1 200 OK`r`nX-Claude2Kiro-Profile: default`r`n"),
                @('no registra', "HTTP/1.1 404 Not Found`r`n")
            )) {
            $escucha = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
            $escucha.Start()
            $ps = [powershell]::Create()
            try {
                $null = $ps.AddScript('param($l, $r) $c = $l.AcceptTcpClient(); $f = $c.GetStream(); $n = $f.Read([byte[]]::new(4096), 0, 4096); $b = [Text.Encoding]::ASCII.GetBytes($r); $f.Write($b, 0, $b.Length); $c.Dispose()')
                $null = $ps.AddArgument($escucha).AddArgument($t[1] + "Content-Length: 0`r`nConnection: close`r`n`r`n").BeginInvoke()
                Assert-Igual (Get-ProxyDelPuerto $escucha.LocalEndpoint.Port) $t[0] $t[1]
            }
            finally {
                $puerto = $escucha.LocalEndpoint.Port
                $escucha.Stop()
                $ps.Dispose()
            }
        }
        Assert-Igual (Get-ProxyDelPuerto $puerto) 'nadie' 'puerto cerrado'
    }

    Test-Caso 'lee la capacidad y la versión del proxy instalado' {
        $cmd = [IO.Path]::Combine($raiz, 'doctor.cmd')
        foreach ($t in @(
                @('"version": "9.9", "capabilities": [ "otra", "request-log-headers" ], "checks": []', '9.9 True'),
                @('"version": "1.12.2", "checks": [ "request-log-headers" ]', '1.12.2 False'),
                @('Unknown command', ' False')
            )) {
            Write-Prueba $cmd "@echo {$($t[0])}`r`n"
            $info = Get-InfoProxy $cmd
            Assert-Igual "$($info.Version) $($info.Registra)" $t[1] $t[0]
        }
    }

    Test-Caso 'un proxy que no contesta o no arranca no se confunde con uno viejo' {
        $lento = [IO.Path]::Combine($raiz, 'lento.cmd')
        Write-Prueba $lento "@ping -n 4 127.0.0.1`r`n"
        $c = New-Caso 'proxy-lento'
        $c.Entorno.Proxy = $lento
        $c.Entorno.InfoProxy = { param($e) Get-InfoProxy $e.Proxy 1 }
        $v = Test-Preparacion $c.Entorno 'kiro-default' '' $c.Salida
        Assert-Igual $v.Problemas.Count 1 'lento: problemas'
        Assert-Contiene $v.Problemas[0] 'no contestó en 1 s' 'lento'
        Assert-Contiene $v.Problemas[0] 'Volvé a correr este script' 'lento'
        Assert-Igual $v.Problemas[0].Contains('git clone') $false 'lento: comando'

        $c.Entorno.Proxy = $c.Entorno.Selector # a text file
        $v = Test-Preparacion $c.Entorno 'kiro-default' '' $c.Salida
        Assert-Igual $v.Problemas.Count 1 'no arranca: problemas'
        Assert-Contiene $v.Problemas[0] 'El proxy instalado no se pudo iniciar: ' 'no arranca'
        Assert-Contiene $v.Problemas[0] 'git clone' 'no arranca'
    }

    Test-Caso '-SoloVerificar termina sin cambios' {
        $c = New-Caso 'solo-verificar'
        Assert-Igual (Invoke-Medicion $c.Entorno 'kiro-default' '' $c.Salida $true) 0 'código'
        Assert-Igual "$($c.Entorno.Cambios.Count) $($c.Entorno.Aperturas) $($c.Entorno.Abiertos)" '0 0 2' 'cambios'
    }

    Test-Caso 'un --switch que falla deja todo como estaba' {
        $c = New-Caso 'switch-falla'
        $c.Entorno.CodigoCambio = 2
        $corrida = Start-Medicion $c
        Assert-Igual ($corrida.PS.EndInvoke($corrida.Espera)) 1 'código'
        Assert-Contiene (Get-Mostrado $corrida) 'El proxy no arrancó en el puerto 8080' 'salida del selector'
        Assert-Contiene (Get-Mostrado $corrida) 'No hubo cambios' 'aviso'
        Assert-Igual ($c.Entorno.Cambios -join ' ') 'kiro-default' 'llamadas a --switch'
        Assert-Igual $c.Entorno.Aperturas 0 'Desktop abierto'
        Assert-Igual (Get-Salidas $c) '' 'archivos'
    }

    Test-Caso 'un selector que no arranca se dice y no parece una vuelta fallida' {
        foreach ($cual in 'kiro-default', 'trabajo') {
            $c = New-Caso "no-arranca-$cual"
            $c.Entorno.Colgado = $cual
            $c.Entorno.CambiarSimulado = $c.Entorno.Cambiar
            $c.Entorno.Cambiar = {
                param($e, $p)
                if ($p -ne $e.Colgado) { return & $e.CambiarSimulado $e $p }
                $e.Estado = { param($e) Invoke-Programa $e.Selector @('--status') 'El selector' 30 }
                return Invoke-Programa $e.Selector @('--switch', $p) 'El selector' 30 $e # a text file
            }
            $corrida = Start-Medicion $c
            Assert-Igual ($corrida.PS.EndInvoke($corrida.Espera)) 1 "$cual`: código"
            $visto = Get-Mostrado $corrida
            Assert-Contiene $visto 'El selector no se pudo iniciar: ' $cual
            Assert-Igual $visto.Contains('No hubo cambios') ($cual -eq 'kiro-default') "$cual`: sin cambios"
            Assert-Igual $visto.Contains('No se pudo volver') ($cual -eq 'trabajo') "$cual`: vuelta"
        }
    }

    Test-Caso 'un --switch que falla después de cambiar el perfil lo devuelve' {
        $c = New-Caso 'switch-a-medias'
        $c.Entorno.CambiarSimulado = $c.Entorno.Cambiar
        $c.Entorno.Cambiar = {
            param($e, $p)
            $r = & $e.CambiarSimulado $e $p
            if ($p -eq 'kiro-default') { $r.Codigo = 2 }
            return $r
        }
        $corrida = Start-Medicion $c
        Assert-Igual ($corrida.PS.EndInvoke($corrida.Espera)) 1 'código'
        Assert-Igual ($c.Entorno.Cambios -join ' ') 'kiro-default trabajo' 'llamadas a --switch'
        Assert-Igual "$($c.Entorno.Activo) $($c.Entorno.Aperturas)" 'trabajo 1' 'perfil y Desktop'
        Assert-Igual (Get-Mostrado $corrida).Contains('No hubo cambios') $false 'aviso'
    }

    # ping stands for a selector that does not answer. It ends by itself.
    Test-Caso 'deja de esperar a un --switch que no contesta y muestra el comando de vuelta' {
        foreach ($cual in 'kiro-default', 'trabajo') {
            $c = New-Caso "colgado-$cual"
            $c.Entorno.Colgado = $cual
            $c.Entorno.CambiarSimulado = $c.Entorno.Cambiar
            $c.Entorno.Cambiar = {
                param($e, $p)
                if ($p -ne $e.Colgado) { return & $e.CambiarSimulado $e $p }
                $e.Cambios.Add($p)
                return Invoke-Programa ([IO.Path]::Combine($env:SystemRoot, 'System32\ping.exe')) @('-n', '8', '127.0.0.1') 'El selector' 1 $e
            }
            $corrida = Start-Medicion $c
            Assert-Igual ($corrida.PS.EndInvoke($corrida.Espera)) 1 "$cual`: código"
            $visto = Get-Mostrado $corrida
            $comando = "& '$($c.Entorno.Selector)' --switch 'trabajo'"
            Assert-Contiene $visto 'El selector todavía no contestó. Se deja de esperar en' $cual
            Assert-Contiene $visto 'puede ser el de antes o el nuevo' $cual
            Assert-Igual ($visto.IndexOf($comando) -ge 0 -and $visto.IndexOf($comando) -lt $visto.IndexOf('Cambiando al perfil')) $true "$cual`: comando antes de cambiar"
            Assert-Igual ($visto.LastIndexOf($comando) -gt $visto.IndexOf('puede ser el de antes')) $true "$cual`: comando al final"
            Assert-Igual $c.Entorno.EnCurso.HasExited $false "$cual`: sigue corriendo"
            if ($cual -eq 'trabajo') {
                Assert-Igual "$($c.Entorno.Cambios -join ' ') $($c.Entorno.Aperturas)" 'kiro-default trabajo 1' $cual
                Assert-Igual (Get-Salidas $c) ($siete -join ' ') "$cual`: archivos"
            }
            else { Assert-Igual "$($c.Entorno.Cambios -join ' ') $($c.Entorno.Aperturas)" 'kiro-default 0' $cual }
        }
    }

    Test-Caso 'con Ctrl+C durante el cambio espera al selector antes de volver' {
        $c = New-Caso 'ctrl-c-cambio'
        $c.Entorno.CambiarSimulado = $c.Entorno.Cambiar
        $c.Entorno.Cambiar = {
            param($e, $p)
            $r = & $e.CambiarSimulado $e $p
            $null = Invoke-Programa ([IO.Path]::Combine($env:SystemRoot, 'System32\ping.exe')) @('-n', '3', '127.0.0.1') 'El selector' 30 $e
            return $r
        }
        $corrida = Start-Medicion $c
        $limite = [datetime]::Now.AddSeconds(30)
        while (-not $c.Entorno.EnCurso -and [datetime]::Now -lt $limite) { [Threading.Thread]::Sleep(20) }
        $corrida.PS.Stop()
        Assert-Contiene (Get-Mostrado $corrida) 'El selector sigue cambiando el perfil' 'aviso'
        Assert-Igual "$($c.Entorno.Cambios -join ' ') $($c.Entorno.Activo)" 'kiro-default trabajo trabajo' "llamadas a --switch`n$(Get-Mostrado $corrida)"
    }

    Test-Caso 'busca el proxy donde lo busca el selector' {
        $carpeta = [IO.Path]::Combine($raiz, 'ruta')
        $carpetas.Add($carpeta)
        $null = [IO.Directory]::CreateDirectory($carpeta)
        $exe = [IO.Path]::Combine($carpeta, 'claude2kiro-proxy.exe')
        $otro = [IO.Path]::Combine($raiz, 'otro.exe')
        Write-Prueba $exe 'x'
        Write-Prueba $otro 'x'
        $no = [IO.Path]::Combine($raiz, 'no')
        Assert-Igual (Get-RutaProxy $otro $carpeta '') $otro 'la variable primero'
        Assert-Igual (Get-RutaProxy "$otro.no" $carpeta '') $exe 'la variable que no es un archivo se saltea'
        Assert-Igual (Get-RutaProxy $raiz $carpeta '') $exe 'la variable que es una carpeta se saltea'
        Assert-Igual (Get-RutaProxy '' $no ".;ruta;;$no;`"$carpeta\`"") $exe 'PATH con comillas'
        Assert-Igual (Get-RutaProxy '' $no "$carpeta\") $exe 'PATH con barra al final'
        Assert-Igual (Get-RutaProxy '' $no '.;ruta') "$no\claude2kiro-proxy.exe" 'no está'
    }

    # PowerShell takes the five quotes as the same one.
    Test-Caso 'los comandos que muestra son una sola instrucción con cualquier ruta' {
        foreach ($signo in "'", [char]0x2018, [char]0x2019, [char]0x201A, [char]0x201B, ';', '#', '$x', '&', '`') {
            $nombre = "o$signo; calc #$signo b"
            $e = @{ Selector = "C:\$nombre\s.exe" }
            Assert-Igual (@(Get-Palabras (Get-ComandoVuelta $e $nombre))[0] -join '|') "$($e.Selector)|--switch|$nombre" "vuelta con $signo"
            Assert-Igual (@(Get-Palabras (Get-ComandoEstado $e))[0] -join '|') "$($e.Selector)|--status" "estado con $signo"

            $exe = [IO.Path]::Combine($raiz, "$nombre.exe")
            foreach ($instalado in $false, $true) {
                if ($instalado) { Write-Prueba $exe 'x' }
                $partes = @(Get-Palabras (Get-ComandoInstalar $exe))
                Assert-Igual $partes.Count 5 "partes con $signo"
                $clon = $partes[0][-1]
                Assert-Igual ($partes[0] -join '|') "git|clone|--branch|main|https://github.com/sgeraldes/claude2kiro.git|$clon" 'clon'
                Assert-Igual ([IO.Path]::GetDirectoryName($clon) + '\') ([IO.Path]::GetTempPath()) 'carpeta del clon'
                Assert-Igual (@($partes[1][0..3] + $partes[1][-3..-1]) -join '|') "go|-C|$clon|build|-o|$exe.nuevo|." 'compilar'
                Assert-Igual ($partes[3] -join '|') "git|-C|$clon|describe|--tags|--always" 'versión'
                Assert-Igual ($partes[4][0..2] -join '|') "$(if ($instalado) { 'Replace' } else { 'Move' })|$exe.nuevo|$exe" 'poner'
                if ($instalado) { Assert-Igual $partes[4][3].StartsWith("$exe.anterior-") $true 'el de antes' }
            }
        }
    }

    # The part that swaps the files runs for real, over a program that is running.
    Test-Caso 'el comando de instalar cambia un proxy en uso y no lo pierde si falla' {
        $carpeta = [IO.Path]::Combine($raiz, "o'brien")
        $carpetas.Add($carpeta)
        $null = [IO.Directory]::CreateDirectory($carpeta)
        $exe = [IO.Path]::Combine($carpeta, 'p.exe')
        $ping = [IO.Path]::Combine($env:SystemRoot, 'System32\ping.exe')
        $pwsh = [Diagnostics.Process]::GetCurrentProcess().MainModule.FileName
        $cambiar = {
            param($comando)
            $null = Invoke-Programa $pwsh @('-NoProfile', '-Command', $comando.Substring($comando.IndexOf(' . && ') + 6)) 'El cambio' 60
        }
        $escritos.Add("$exe.nuevo")
        $escritos.Add($exe)
        [IO.File]::Copy($ping, "$exe.nuevo")
        & $cambiar (Get-ComandoInstalar $exe)
        Assert-Igual ([IO.File]::Exists($exe)) $true 'sin proxy instalado'

        $comando = Get-ComandoInstalar $exe
        $anterior = "$carpeta\" + [regex]::Match($comando, 'p\.exe\.anterior-[\d-]+').Value
        $escritos.Add($anterior)
        & $cambiar $comando
        Assert-Igual ([IO.File]::Exists($exe)) $true 'falta el nuevo: queda el de antes'

        $corre = @{ EnCurso = $null }
        $null = Invoke-Programa $exe @('-n', '6', '127.0.0.1') 'El proxy' 1 $corre
        Write-Prueba "$exe.nuevo" 'dos'
        & $cambiar $comando
        Assert-Igual $corre.EnCurso.HasExited $false 'el de antes sigue corriendo'
        Assert-Igual ([IO.File]::ReadAllText($exe)) 'dos' 'el nuevo'
        Assert-Igual ([IO.FileInfo]::new($anterior).Length) ([IO.FileInfo]::new($ping).Length) 'el de antes se conserva'
        $corre.EnCurso.WaitForExit() # a running program cannot be deleted
    }

    Test-Caso 'avisa si no puede leer la ruta de un proceso claude' {
        $null = @(Get-RutasClaude)
        $c = New-Caso 'ilegibles'
        $c.Entorno.Ilegibles = 2
        $corrida = Start-Medicion $c
        Assert-Igual ($corrida.PS.EndInvoke($corrida.Espera)) 0 'código'
        Assert-Contiene (Get-Mostrado $corrida) 'No se pudo leer la ruta de 2 procesos claude' 'aviso'
    }

    Test-Caso 'oculta las credenciales del log de Desktop' {
        $token = 'abc123DEF456' * 4
        foreach ($t in @(
                @('{"inferenceGatewayApiKey":"a b\"c","url":"http://x"}', '{"inferenceGatewayApiKey":"[oculto]","url":"http://x"}'),
                @('"{\"gatewayToken\":\"corto\",\"n\":1}"', '"{\"gatewayToken\":\"[oculto]\",\"n\":1}"'),
                @('"{\"gatewayToken\":\"a\\\"b\",\"n\":1}"', '"{\"gatewayToken\":\"[oculto]\",\"n\":1}"'),
                @("  apiKey: 'corto',`n  modo: '3p'", "  apiKey: '[oculto]',`n  modo: '3p'"),
                @("client_secret:`n  corto`nfin", "client_secret:`n  [oculto]`nfin"),
                @('Authorization: Bearer corto fin', 'Authorization: [oculto] fin'),
                @('"password": "sin cierre y', '"password": [oculto]'),
                @('apiKeys: ["a", "b"], n: 1', 'apiKeys: [oculto], n: 1'),
                @('envío bearer abcdefghijkl123 listo', 'envío bearer [oculto] listo'),
                @('usa sk-ant-abc_12345678 y eyJhbGciOi.JIUzI1', 'usa [oculto] y [oculto]'),
                @("suelto $token fin", 'suelto [oculto] fin'),
                # Header lists
                @('{"h":[{"name":"x-gw","value":"s3cr3t"},{"name":"b","value":"c d"}]}', '{"h":[{"name":"x-gw","value":"[oculto]"},{"name":"b","value":"[oculto]"}]}'),
                @('{"value":"s3cr3t","name":"x-gw"}', '{"value":"[oculto]","name":"x-gw"}'),
                @('"[{\"name\":\"x-gw\",\"value\":\"s3cr3t\"}]"', '"[{\"name\":\"x-gw\",\"value\":\"[oculto]\"}]"'),
                @("{ name: 'x-gw',`n  value: 's3cr3t' }", "{ name: 'x-gw',`n  value: '[oculto]' }"),
                @('{"key":"x-gw","value":"s3cr3t"}', '{"key":"[oculto]","value":"[oculto]"}'),
                @('{"inferenceGatewayHeaders":{"x-gw":"s3cr3t"},"n":1}', '{"inferenceGatewayHeaders":[oculto],"n":1}'),
                # Short names
                @('{"pass":"a","pwd":"b","passphrase":"c","n":1}', '{"pass":"[oculto]","pwd":"[oculto]","passphrase":"[oculto]","n":1}'),
                @('{"auth":"a","jwt":"b.c","sig":"d","sid":"e"}', '{"auth":"[oculto]","jwt":"[oculto]","sig":"[oculto]","sid":"[oculto]"}'),
                @('{"credentials":{"user":"a","x":{"y":"b"}},"n":1}', '{"credentials":[oculto],"n":1}'),
                @('credentials: { user: "a", x: "b', 'credentials: [oculto]'),
                @('Cookie: a=b; c=d', 'Cookie: [oculto]'),
                # URLs
                @('url=http://user:p@ss@127.0.0.1:8080/ fin', 'url=http://[oculto]@127.0.0.1:8080/ fin'),
                @('GET /x?X-Amz-Signature=deadbeef01&foo=1', 'GET /x?X-Amz-Signature=[oculto]&foo=1'),
                @('GET /x?api_key=abc123&foo=1&bar=2 200', 'GET /x?api_key=[oculto]&foo=1&bar=2 200'),
                # Without a separator
                # The flag is put together here so that secret scanners do not take
                # this sample for a real command line.
                @(('claude --pass' + 'word valor --verbose'), ('claude --pass' + 'word [oculto] --verbose')),
                @('inferenceGatewayApiKey abc123 loaded', 'inferenceGatewayApiKey [oculto] loaded')
            )) {
            Assert-Igual (Hide-Claves $t[0]) $t[1] 'oculto'
            Assert-Igual (Hide-Claves $t[1]) $t[1] 'oculto dos veces'
        }
    }

    Test-Caso 'deja legible el resto del log de Desktop' {
        foreach ($linea in @(
                '[custom-3p] 3P mode active, gateway http://127.0.0.1:8080 models=[a,b]'
                '[custom-3p] inferenceGatewayApiKey configured: true'
                '[custom-3p] model list: http://127.0.0.1:8080/v1/models?limit=20&beta=true'
                '[custom-3p] 3P mode active, sesión 0f8fad5b-d9cb-469f-a165-70867728950e'
                '[managedConfig] hasApiKey: true, token: null'
                '{"name":"claude","version":"19.1"} https://x.test/npm/pkg@1.2.3'
            )) {
            Assert-Igual (Hide-Claves $linea) $linea 'sin cambios'
        }
    }

    Test-Caso 'avisa en resultado.md si falta el principio de un log' {
        $c = New-Caso 'falta-principio'
        $c.Entorno.LeerSimulado = $c.Entorno.Leer
        $c.Entorno.Leer = {
            param($e, $p)
            if (-not $e.Lecturas) { foreach ($log in $e.LogDesktop, $e.LogDelDia) { [IO.File]::WriteAllText($log, "otro`n") } }
            & $e.LeerSimulado $e $p
        }
        Assert-Igual (Invoke-Medicion $c.Entorno 'kiro-default' '' $c.Salida $false) 0 'código'
        $resultado = [IO.File]::ReadAllText([IO.Path]::Combine($c.Salida, 'resultado.md'))
        Assert-Contiene $resultado 'Falta el principio de `desktop-main.log`' 'Desktop'
        Assert-Contiene $resultado 'Falta el principio de `proxy.log`' 'proxy'
        Assert-Contiene ([IO.File]::ReadAllText([IO.Path]::Combine($c.Salida, 'desktop-main.log'))) 'otro' 'lo que queda'
    }

    Test-Caso 'el recorrido completo guarda los siete archivos y vuelve al perfil' {
        $c = New-Caso 'completo'
        Assert-Igual (Invoke-Medicion $c.Entorno 'kiro-default' '' $c.Salida $false) 0 'código'
        Assert-Igual (Get-Salidas $c) ($siete -join ' ') 'archivos'
        Assert-Igual ($c.Entorno.Cambios -join ' ') 'kiro-default trabajo' 'llamadas a --switch'
        Assert-Igual $c.Entorno.Aperturas 2 'veces que se abrió Desktop'
        $leer = { param($n) [IO.File]::ReadAllText([IO.Path]::Combine($c.Salida, $n)) }
        $resultado = & $leer 'resultado.md'
        Assert-Igual $resultado.Contains('Falta el principio') $false 'logs enteros'
        Assert-Contiene ($resultado -split "`n")[0] 'también las de otras sesiones' 'primera línea'
        Assert-Contiene $resultado '19.0.0-simulado' 'versión'
        foreach ($k in $Comprobaciones) { Assert-Contiene $resultado "| $($k[0]) |" 'comprobación' }
        Assert-Igual $resultado.Contains('se interrumpió') $false 'completa'
        Assert-Igual ((& $leer 'desktop-main.log') -split "`n").Count 4 'líneas de Desktop'
        Assert-Igual ((& $leer 'desktop-custom3p.txt').Trim() -split "\r?\n").Count 2 'líneas custom-3p'
        foreach ($n in 'desktop-main.log', 'desktop-custom3p.txt') {
            Assert-Contiene (& $leer $n) 'inferenceGatewayApiKey: "[oculto]"' $n
            Assert-Igual (& $leer $n).Contains('clave-de-mentira') $false "$n`: clave"
        }
        Assert-Igual (& $leer 'proxy.log').Contains('anterior a la medición') $false 'log anterior'
        Assert-Contiene (& $leer 'proxy-resumen.txt') 'Pedidos: 1' 'resumen'
        Assert-Contiene (& $leer 'status-antes.txt') 'Activo: trabajo' 'estado antes'
        Assert-Contiene (& $leer 'status-despues.txt') 'Activo: kiro-default' 'estado después'
        Assert-Igual (Test-Preparacion $c.Entorno 'kiro-default' '' $c.Salida).Problemas.Count 1 'no pisa una medición'
    }

    Test-Caso 'una respuesta que no es s, n, p ni x se vuelve a pedir' {
        $e = @{ Dadas = [Collections.Generic.Queue[string]]::new([string[]]('q', '', ' P ', 'a | b')); Leer = { param($e, $p) $e.Dadas.Dequeue() } }
        $r = Read-Comprobacion $e 'chat' 'algo' 1 1
        Assert-Igual "$($r.Respuesta) $(ConvertTo-Celda $r.Nota)" 'parcial a \| b' 'respuesta'
    }

    Test-Caso 'vuelve al perfil cuando una comprobación lanza error, y guarda lo respondido' {
        $c = New-Caso 'error'
        $c.Entorno.Leer = { param($e, $p) $e.Lecturas++; if ($e.Lecturas -gt 4) { throw 'falla de prueba' }; 's' }
        $mensaje = ''
        try { $null = Invoke-Medicion $c.Entorno 'kiro-default' '' $c.Salida $false } catch { $mensaje = "$_" }
        Assert-Igual $mensaje 'falla de prueba' 'error'
        Assert-Igual ($c.Entorno.Cambios -join ' ') 'kiro-default trabajo' 'llamadas a --switch'
        Assert-Igual "$($c.Entorno.Activo) $($c.Entorno.Aperturas)" 'trabajo 2' 'perfil y Desktop'
        Assert-Igual (Get-Salidas $c) ($siete -join ' ') 'archivos'
        $resultado = [IO.File]::ReadAllText([IO.Path]::Combine($c.Salida, 'resultado.md'))
        Assert-Contiene $resultado 'se interrumpió' 'aviso'
        Assert-Contiene $resultado '| modelos |' 'respuesta dada'
        Assert-Igual $resultado.Contains('| chat |') $false 'respuesta no dada'
        Assert-Contiene ([IO.File]::ReadAllText([IO.Path]::Combine($c.Salida, 'status-despues.txt'))) 'kiro-default' 'estado antes de volver'
    }

    # Ctrl+C stops the pipeline, and then most cmdlets do not run. The return
    # starts a real program, as the selector is.
    Test-Caso 'vuelve al perfil cuando se interrumpe con Ctrl+C' {
        $c = New-Caso 'ctrl-c'
        $c.Entorno.Leer = { param($e, $p) $e.Lecturas++; if ($e.Lecturas -gt 2) { while ($true) { [Threading.Thread]::Sleep(20) } }; 's' }
        $c.Entorno.CambiarSimulado = $c.Entorno.Cambiar
        $c.Entorno.Cambiar = {
            param($e, $perfil)
            $r = Invoke-Programa ([IO.Path]::Combine($env:SystemRoot, 'System32\cmd.exe')) @('/c', 'echo', $perfil) 'El selector' 30 $e
            $null = & $e.CambiarSimulado $e $r.Texto
            return $r
        }
        $corrida = Start-Medicion $c
        $limite = [datetime]::Now.AddSeconds(30)
        while ($c.Entorno.Lecturas -lt 3 -and [datetime]::Now -lt $limite) { [Threading.Thread]::Sleep(20) }
        Assert-Igual $c.Entorno.Lecturas 3 'lecturas antes de interrumpir'
        $corrida.PS.Stop()
        Assert-Igual $corrida.PS.InvocationStateInfo.State 'Stopped' 'interrumpido'
        Assert-Igual ($c.Entorno.Cambios -join ' ') 'kiro-default trabajo' "llamadas a --switch`n$(Get-Mostrado $corrida)"
        Assert-Igual $c.Entorno.Aperturas 2 'veces que se abrió Desktop'
        Assert-Igual (Get-Salidas $c) ($siete -join ' ') "archivos`n$(Get-Mostrado $corrida)"
        Assert-Contiene ([IO.File]::ReadAllText([IO.Path]::Combine($c.Salida, 'proxy-resumen.txt'))) 'safeguards' 'resumen entero'
    }

    Test-Caso 'si no puede volver, muestra el comando y termina con error' {
        foreach ($modo in 'falla', 'abandona') {
            $c = New-Caso "vuelta-$modo"
            $c.Entorno.CambiarSimulado = $c.Entorno.Cambiar
            if ($modo -eq 'falla') {
                $c.Entorno.Cambiar = { param($e, $p) if ($p -eq 'trabajo') { $e.CodigoCambio = 2 }; & $e.CambiarSimulado $e $p }
            }
            else {
                $c.Entorno.Leer = { param($e, $p) throw 'falla de prueba' }
                $c.Entorno.Abandona = { param($e) $true }
            }
            $corrida = Start-Medicion $c
            $codigo = 1
            try { $codigo = $corrida.PS.EndInvoke($corrida.Espera) }
            catch { Assert-Contiene "$_" 'falla de prueba' $modo }
            Assert-Igual $codigo 1 "$modo`: código"
            Assert-Contiene (Get-Mostrado $corrida) 'No se pudo volver al perfil trabajo' $modo
            Assert-Contiene (Get-Mostrado $corrida) "& '$($c.Entorno.Selector)' --switch 'trabajo'" $modo
            Assert-Igual (Get-Mostrado $corrida).Contains('Ctrl+C no corta este paso') ($modo -eq 'falla') "$modo`: Ctrl+C"
            Assert-Igual (Get-Salidas $c) ($siete -join ' ') "$modo`: archivos"
        }
    }

    Test-Caso 'el resumen del proxy cuenta un log de ejemplo' {
        $ruta = [IO.Path]::Combine($raiz, 'ejemplo.log')
        $previo = '{"model":"m","ñ":1,"s'
        $lineas = @(
            '[2026-12-29 10:00:00.000] [INF] Kiro metering: 0.2 credits'
            '[2026-12-29 10:00:01.000] [REQ] ["aaaa0001":000001] "m POST /v1 ua=\"falso\"" POST /v1/messages beta="a-1,b-2" origin="app://localhost" host="localhost:8080" ua="Claude/19 (\"x\" \x7c ñ)" | @size:40@' + $previo + 'tream":true}'
            '[2026-12-29 10:00:01.500] [RES] ["aaaa0001":000001] 200 /v1/messages (1s)'
            # The shared part ends inside the name of the field.
            '[2026-12-29 10:00:02.000] [REQ] ["aaaa0001":000002] "m" POST /v1/messages beta="a-1,b-2" host="127.0.0.1:8080" ua="Claude/19 (\"x\" \x7c ñ)" | @size:60@@delta prev=000001 shared=' + $Utf8.GetByteCount($previo) + ' tail=20@afeguards":{},"t":[]}'
            # The field is only in the shared part.
            '[2026-12-29 10:00:03.000] [REQ] ["aaaa0001":000003] "m" POST /v1/messages beta="c-3"… (cut) host="localhost:8080" | @size:60@@delta prev=000002 shared=41 tail=3@1]}'
            '[2026-12-29 10:00:04.000] [REQ] [bbbb0002:000009] m POST /v1/messages | @size:60@@delta prev=000008 shared=300 tail=20@,"safeguards":{}}'
            '[2026-12-29 10:00:05.000] [REQ] [000010] m POST /v1/messages/count_tokens ua="curl" | @size:60@{"messages":"dice \"safeguards\" y beta=\"no\"",'
            '  "safeguards": {}}'
            '[2026-12-29 10:00:06.000] [ERR] Requests to the host "malo.example" are not allowed; use localhost or 127.0.0.1 ("GET /health")'
            '[2026-12-29 10:00:07.000] [ERR] Requests from the origin "https://malo.example" are not allowed ("POST /v1/messages")'
            '[2026-12-29 10:00:08.000] [ERR] Otro error'
            # A parameter of a tool.
            '[2026-12-29 10:00:09.000] [REQ] [000011] "m" POST /v1/messages | @size:60@{"tools":[{"properties":{"safeguards":{}}}]}'
        )
        Write-Prueba $ruta (($lineas -join "`n") + "`n")
        $esperado = @(
            'El log es de todos los proxies de esta máquina: el valor de ua= dice qué programa hizo cada pedido.', ''
            'Pedidos: 6', '  5  /v1/messages', '  1  /v1/messages/count_tokens', ''
            'Valores de beta=: 2', '  2  "a-1,b-2"', '  1  "c-3"… (cut)', ''
            'Valores de origin=: 1', '  1  "app://localhost"', ''
            'Valores de host=: 2', '  2  "localhost:8080"', '  1  "127.0.0.1:8080"', ''
            'Valores de ua=: 2', '  2  "Claude/19 (\"x\" \x7c ñ)"', '  1  "curl"', ''
            'Valores recortados por el proxy: 1. Los marca (cut).', ''
            'Pedidos rechazados por guardLocal: 2', "  $($lineas[8])", "  $($lineas[9])", ''
            'Pedidos con el campo "safeguards": 3', '  1  "Claude/19 (\"x\" \x7c ñ)"', '  1  "curl"', '  1  sin ua='
            'Pedidos que nombran "safeguards" y no se pudieron leer enteros: 1. Hay que mirarlos en proxy.log.'
            'Pedidos que siguen a uno anterior a la medición: 1. De ellos se revisó solo la parte nueva.', ''
        ) -join "`n"
        Assert-Igual (Get-ResumenProxy $ruta) $esperado 'resumen'

        Write-Prueba $ruta "[2026-12-29 10:00:01.000] [REQ] [000001] m POST /v1/messages | {}`n"
        Assert-Contiene (Get-ResumenProxy $ruta) 'ese proxy es anterior' 'proxy sin las cabeceras'
    }

    Test-Caso 'junta el log del proxy si gira, se comprime o cambia el día' {
        $carpeta = [IO.Path]::Combine($raiz, 'giros')
        $carpetas.Add($carpeta)
        $null = [IO.Directory]::CreateDirectory($carpeta)
        $en = { param($n) [IO.Path]::Combine($carpeta, $n) }
        $e = @{ LogsProxy = $carpeta }
        $pos = @{ Dia = '2026-12-29'; Proxy = [long]6; ProxyAnteriores = @('2026-12-28.log', '2026-12-29.090000.000.log', '2026-12-29.log') }
        Write-Gzip (& $en '2026-12-28.log.gz') "ayer`n"
        Write-Gzip (& $en '2026-12-29.090000.000.log.gz') "girado antes`n"
        Write-Gzip (& $en '2026-12-29.110000.000.log.gz') "viejo`nuno`n"
        Write-Prueba (& $en '2026-12-29.120000.000.log') "dos`n"
        Write-Gzip (& $en '2026-12-29.120000.000.log.gz') 'a medio comprimir'
        Write-Prueba (& $en '2026-12-29.log') "tres`n"
        Write-Prueba (& $en '2026-12-30.log') "cuatro`n"
        Write-Prueba (& $en 'review48.txt') "otro`n"
        $destino = & $en 'junto.txt'
        $escritos.Add($destino)
        Copy-Tramos @(Get-TramosProxy $e $pos) $destino
        Assert-Igual ([IO.File]::ReadAllText($destino)) "uno`ndos`ntres`ncuatro`n" 'tramos'
    }

    Test-Caso 'encuentra el log de Desktop si cambió de nombre' {
        $c = New-Caso 'desktop-gira'
        $pos = Get-Posicion $c.Entorno
        $viejo = [IO.Path]::Combine($c.Salida, 'simulado', 'main1.log')
        $escritos.Add($viejo)
        Add-Texto $c.Entorno.LogDesktop "uno`n"
        [IO.File]::Move($c.Entorno.LogDesktop, $viejo)
        # As long as the one before, so the size alone does not tell.
        Add-Texto $c.Entorno.LogDesktop (('x' * $pos.Desktop) + "`n")
        $destino = [IO.Path]::Combine($raiz, 'desktop-junto.txt')
        $escritos.Add($destino)
        Copy-Tramos @(Get-TramosDesktop $c.Entorno $pos) $destino
        Assert-Igual ([IO.File]::ReadAllText($destino)) ("uno`n" + ('x' * $pos.Desktop) + "`n") 'tramos'
    }

    Test-Caso 'distingue Claude Desktop de Claude Code por la ruta' {
        Assert-Igual (Get-VersionDeRuta 'C:\Program Files\WindowsApps\Claude_1.19.2.0_x64__pzs8sxrjxfjjc\app\claude.exe') '1.19.2.0' 'Desktop'
        Assert-Igual (Get-VersionDeRuta 'C:\Users\x\.local\bin\claude.exe') '' 'Code'
    }

    Test-Caso 'la lista de comprobaciones es la de la spec' {
        $spec = [IO.File]::ReadAllText([IO.Path]::Combine($PSScriptRoot, '..\docs\specs\medicion-desktop.md'))
        $tabla = $spec.Substring($spec.IndexOf('### Lista de comprobaciones'))
        $filas = @([regex]::Matches($tabla, '(?m)^\| ([a-z-]+) \| (.*) \|\r?$') | ForEach-Object { "$($_.Groups[1].Value) $($_.Groups[2].Value)" })
        Assert-Igual (@($Comprobaciones | ForEach-Object { "$($_[0]) $($_[1])" }) -join "`n") ($filas -join "`n") 'lista'
    }

    Test-Caso 'el script no cierra procesos, no borra y no toca el registro' {
        $texto = [IO.File]::ReadAllText($script)
        foreach ($no in 'Stop-Process', 'taskkill', '.Kill(', 'CloseMainWindow', 'HKCU:', 'HKLM:', 'Microsoft.Win32',
            'Remove-Item', 'Delete(', 'Stop-Service', 'Start-Process', 'Invoke-Expression') {
            Assert-Igual $texto.Contains($no) $false $no
        }
    }

    Test-Caso '-Simulado corre de punta a punta desde la línea de comandos' {
        $salida = [IO.Path]::Combine($raiz, 'consola')
        $carpetas.Add($salida)
        $r = Invoke-Programa ([Diagnostics.Process]::GetCurrentProcess().MainModule.FileName) @('-NoProfile', '-File', $script, '-Simulado', '-Salida', $salida) 'La simulación' 120
        Assert-Igual $r.Codigo 0 "código`n$($r.Texto)"
        Assert-Igual (Get-Salidas @{ Salida = $salida }) ($siete -join ' ') 'archivos'
    }
}
finally {
    try {
        # Each file by its name, and each folder only once empty: something else in
        # there makes this fail instead of being deleted.
        foreach ($ruta in $escritos) { [IO.File]::Delete($ruta) }
        foreach ($carpeta in $carpetas) {
            foreach ($nombre in $siete) {
                $ruta = [IO.Path]::Combine($carpeta, $nombre)
                if ([IO.File]::Exists($ruta)) { [IO.File]::Delete($ruta) }
            }
            $maquina = [IO.Path]::Combine($carpeta, 'simulado')
            if ([IO.Directory]::Exists($maquina)) {
                $hoy = [datetime]::Now
                foreach ($nombre in 'selector.txt', 'proxy.txt', 'main.log', $hoy.ToString("yyyy-MM-dd'.log'"), $hoy.AddDays(-1).ToString("yyyy-MM-dd'.log'")) {
                    [IO.File]::Delete([IO.Path]::Combine($maquina, $nombre))
                }
                [IO.Directory]::Delete($maquina)
            }
            if ([IO.Directory]::Exists($carpeta)) { [IO.Directory]::Delete($carpeta) }
        }
        [IO.Directory]::Delete($raiz)
    }
    catch {
        $fallas++
        Write-Host "FALLA  borrar los archivos de las pruebas en $raiz`n  $_" -ForegroundColor Red
    }
}

if ($fallas) {
    Write-Host "Fallaron $fallas pruebas." -ForegroundColor Red
    exit 1
}
Write-Host 'Todas las pruebas pasaron.'
exit 0
