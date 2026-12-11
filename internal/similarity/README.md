# Detecção de Duplicatas e Mídias Semelhantes no PhotoPrism

**Last Updated:** December 9, 2026

## Como o Índice Identifica Cópias

Ao indexar um original, o PhotoPrism calcula o SHA-1 dos bytes, procura o hash no índice de arquivos e registra o caminho de uma cópia na tabela `duplicates`. Salvar uma imagem espelhada altera os bytes. Mudar somente os metadados ou recomprimir a imagem também pode alterar esse hash. A ordenação existente por semelhança usa cor, localização e uma diferença de luminância. Ela ordena resultados e não confirma pares. A nova página conserva as duas informações, a identidade dos bytes e a evidência perceptual. [Indexação](../photoprism/index_mediafile.go) · [SHA-1](../../pkg/fs/hash.go) · [Ordenação](../entity/search/photos.go)

## Instalação e Uso

A página fica em **Biblioteca → Duplicatas e mídias semelhantes** (`/similarity`). O SHA-1 usa o índice existente e funciona sem ferramentas adicionais. Para incluir todos os extratores na imagem de desenvolvimento desta branch, execute `docker compose build --build-arg WITH_SIMILARITY=true photoprism`. O Dockerfile de produção em `docker/photoprism/stonking` também aceita esse argumento. A instalação baixa bibliotecas e um modelo de reconhecimento de fala. Os scans processam os originais localmente. [Instalador](../../scripts/dist/install-similarity.sh)

1. Indexe os originais. O indexador reconhece MP3, FLAC, WAV, M4A, Opus e Ogg de áudio como itens da biblioteca.
2. Escolha um algoritmo em **Scans and Thresholds**, ajuste a porcentagem e execute **Run Scan**. Um vídeo pode fornecer quadros para um scan visual e faixas para um scan de áudio. Os vídeos sem faixa de áudio não participam dessa comparação.
3. Marque os algoritmos que deseja consultar e clique em **Search**. A página informa se falta um scan para cobrir o limite solicitado. Elevar o limite filtra os resultados já calculados. Reduzi-lo abaixo do limite de recuperação exige nova comparação.
4. Selecione fotos, vídeos, áudios ou todos os tipos. **Best Match** prioriza o número de algoritmos que confirmaram o par e usa a média das pontuações como desempate. **Most Duplicates** prioriza a quantidade de itens associados ao centro. A porcentagem é a escala de comparação de cada algoritmo, sem interpretação probabilística.
5. Para empilhar, selecione os algoritmos de confirmação, o mínimo de cada um e o número exigido de confirmações. **Preview Stacks** mostra a proposta. **Stack These Results** aplica a página revisada. Todo membro precisa corresponder diretamente ao centro. **Saved Stacks** permite reabrir ou desfazer pilhas mesmo depois de trocar os filtros. A busca `stack:true` da biblioteca inclui os centros. As associações preservam arquivos, proprietários, álbuns e permissões de cada membro.
6. Para atualizar o índice após mudanças na biblioteca, marque **Incremental** ao iniciar o scan. O worker periódico retoma os algoritmos habilitados. A página permite acompanhar e cancelar cada execução.

## Catálogo de Scans

| Aplicação | Algoritmos disponíveis individualmente | Como interpretar |
| --- | --- | --- |
| Bytes idênticos | SHA-1 | Uma cópia física conhecida pode aparecer como caminho adicional do mesmo item. |
| Fotos e quadros | aHash, dHash horizontal e vertical, pHash, pHash simples, wHash, ColorHash, hash resistente a recorte | Os hashes curtos permitem comparar bits rapidamente. O hash de recorte compara segmentos da imagem. |
| Fotos e quadros | PDQ, Blockhash, OpenCV AverageHash, PHash, BlockMeanHash nos modos 0 e 1, Marr-Hildreth, RadialVarianceHash, ColorMomentHash | PDQ compara oito orientações e identifica a transformação. Quadros com qualidade PDQ abaixo de 50 são excluídos. Correlação radial e distância dos momentos de cor têm escalas próprias. |
| Fotos e quadros | libpHash DCT, Marr-Hildreth e digest radial | As assinaturas e comparadores são específicos da implementação. |
| Vídeos | vPDQ, assinatura MPEG-7 do FFmpeg, VideoHash, TMK+PDQF, DCT temporal de libpHash | vPDQ usa quadros PDQ, distância de até 31 bits e cobertura em deslocamento temporal consistente. MPEG-7 usa o extrator do FFmpeg e um comparador local de sequências alinhadas. |
| Áudio independente e faixas de vídeo | Chromaprint, audfprint, hash de áudio Bark de libpHash | Chromaprint e Bark comparam sequências de subassinaturas. audfprint procura marcos espectrais com o mesmo deslocamento temporal. |
| Conteúdo binário | ssdeep, TLSH, sdhash, LZJD | Priorizam arquivos com estrutura ou trechos em comum. A variante local de LZJD usa um esboço de até 1.024 hashes BLAKE2s de frases Lempel-Ziv. |
| Texto associado à mídia | MinHash com índice LSH por bandas, SimHash, hash de texto de libpHash | Usam legendas, OCR local do Tesseract e transcrição do whisper.cpp. A evidência identifica a origem e o tempo quando disponível. |

O catálogo dispõe de 35 extratores adicionais. As bibliotecas Thorn perception e pyacoustid descritas no ZIP também oferecem acesso a algoritmos já representados. PhotoDNA depende do SDK licenciado da Microsoft e fica fora deste catálogo.

## Custo e Escolha do Algoritmo

Para fotos espelhadas, comece com **PDQ**. Para uma primeira busca por redimensionamentos e recompressões, **dHash** é uma opção de baixo custo, e **pHash** fornece uma segunda medida visual. Para áudio, comece com **Chromaprint** para gravações inteiras e avalie **audfprint** para trechos. Para vídeos, comece com **vPDQ** quando a evidência por quadro for importante. OCR, transcrição, comparação por segmentos e análises temporais completas têm custo adicional.

Medição local em x86-64 com um quadro sintético assimétrico de 320 × 240 já decodificado e 50 extrações por algoritmo. O tempo é a média por extração. A última coluna mostra a resposta ao espelhamento horizontal desse quadro.

| Algoritmo | ms por extração | Similaridade após espelhar |
| --- | ---: | ---: |
| dHash horizontal | 0,21 | 0% |
| pHash | 0,45 | 50% |
| aHash | 0,56 | 6,2% |
| PDQ com oito orientações | 0,64 | 100% |
| Hash resistente a recorte | 83,51 | 0% |

Em um vídeo sintético de 12 s, 320 × 240, 15 quadros/s, a extração mediana em três repetições após aquecimento levou 82 ms para Chromaprint, 105 ms para audfprint e 115 ms para Bark, incluindo a preparação da faixa de áudio. Para as imagens do mesmo vídeo, medimos 18 ms para libpHash temporal, 37 ms para MPEG-7, 52 ms para TMK, 91 ms para vPDQ e 729 ms para VideoHash. Esses números comparam tempo de extração nesse clipe. A escolha para um acervo depende também de quais transformações o algoritmo reconhece.

Uma comparação de 100.000 assinaturas dHash sintéticas de 64 bits, com um par idêntico inserido, levou 9,63 s com o mínimo de 90% e 0,09 s com 100%. Esses tempos medem apenas a busca de pares em memória. Tempo de decodificação, banco de dados, quantidade de candidatos e distribuição do acervo afetam o tempo total. Os comparadores sem índice específico ainda percorrem pares e podem ser caros em grandes bibliotecas.

## Arquitetura e Plano de Adoção

Ao reduzir o mínimo de uma varredura, por exemplo de 88% para 87%, a busca amplia o conjunto de candidatos. Para um par já publicado pelo mesmo algoritmo, o worker reaproveita a pontuação, a distância e o detalhe quando as revisões das duas assinaturas continuam válidas. Candidatos sem evidência válida passam pelo comparador. A API informa em `Jobs[algoritmo].Reused` quantos resultados da execução atual aproveitaram uma pontuação anterior. Em instalações antigas, o manifesto completo e idêntico também permite recuperar pontuações anteriores à gravação de revisões por par.

1. **Ingestão e persistência.** As entidades de scans, assinaturas, evidências e membros de pilhas têm migrações para SQLite e MariaDB. Cada assinatura leva uma revisão das entradas. A publicação troca a geração dos pares em transação ao concluir o processamento.
2. **Extração e recuperação.** O backend Go executa um processo Python por scan, reutiliza assinaturas já calculadas e limita a concorrência. O OCR e as transcrições são compartilhados entre os três scans de texto no diretório privado `similarity/text` do cache. O worker usa índices para hashes binários de tamanho fixo e para assinaturas com marcos ou permutações em comum.
3. **Validação no acervo.** Execute primeiro PDQ, dHash e pHash numa amostra contendo espelhamentos, recompressões, imagens sem relação e fotos com fundos parecidos. Para áudio e vídeo, inclua transcodificações, trechos e vídeos com a mesma música e imagens diferentes. Meça acertos, falsos positivos e duração por scan antes de definir os limites de empilhamento do acervo.
4. **Revisão e operação.** Habilite os scans incrementais que trouxeram resultados úteis. Exigir dois algoritmos aumenta a exigência de confirmação. Métodos que medem características parecidas podem concordar no mesmo falso positivo. Para espelhamentos, exigir um segundo algoritmo sensível à orientação pode excluir um par corretamente reconhecido pelo PDQ.

A instalação padrão do worker usa `/opt/photoprism/similarity/bin/python`. `PHOTOPRISM_SIMILARITY_PYTHON` seleciona outro interpretador. `PHOTOPRISM_OCR_LANGUAGES` define os idiomas do Tesseract (padrão `por+eng`). `PHOTOPRISM_WHISPER_MODEL` seleciona um modelo local diferente. Com o runtime instalado, execute `PHOTOPRISM_TEST_SIMILARITY=1 /opt/photoprism/similarity/bin/python -m unittest discover -s internal/similarity` na raiz do repositório para testar os extratores com mídia gerada localmente.

## Direct Photo Pair Search

In Library → Duplicates and Similar Media → Photo Pairs, choose one or more visual algorithms and an inclusive range for each. The initial selection is dHash at 90–100%, with one confirmation. Search the visible library or select a file to keep that version fixed. Each algorithm votes on the same two files. For two photos with several files, the result shows the pair with the most votes, then the highest mean of those votes, then the lowest file identifiers in display order. Each vote includes its percentage, native score and evidence. PDQ also identifies the winning transformation in the scanner’s original comparison direction.

`POST /api/v1/similarity/pairs/photos` accepts `Algorithms`, `Minimum` and `Maximum` maps keyed by algorithm ID, `Quorum`, `Stack`, optional `FileUID`, `Count` (1–250, default 25), and `Cursor`. Use `Next` for the next page under the same filters. The response reports eligible and indexed files, missing signatures, stale or invalid signatures, and previews pending validation per algorithm. A new search includes signatures that have since become valid. An optional `RequestID` lets the client read progress for its session at `GET /api/v1/similarity/pairs/photos/progress/{id}`. Cancelling the HTTP request interrupts the search. Searching uses existing signatures and leaves the extraction queue unchanged.

The sixteen binary comparators use the extractor’s bit width and select between exact lookups, a block index and a direct scan. Crop, radial variance, color moment and Radon use batches with the scanner’s native scores. An inclusive range of 0–0 accepts a measured zero for two valid signatures. Signatures missing from either file contribute zero votes. The SHA-1 byte comparison is available in Groups.

### Legacy dHash API

`POST /api/v1/similarity/pairs/dhash` accepts JSON fields `Minimum` (0 through 100), optional `FileUID`, `Count` (1 through 250, default 25), and `Cursor`. Each page returns both files, the native bit distance, the normalized score, and a `Next` cursor. The threshold is inclusive and a score must be positive. Results use stable logical photo UID order. Every request reapplies visibility and returns current signature coverage. If indexing progresses, a fresh search includes new pairs before the current cursor.

The search reads existing dHash signatures and caches their eight-byte representation in `similarity_prints` under `dhash-u64-v1`. Deleting only these derived records rebuilds the cache on the next query. Changing the threshold does not extract signatures or publish matches. Coverage counts eligible **files**. Missing, obsolete or invalid signatures and historical preview signatures awaiting verification are reported separately. Preview verification runs in the background. Search again to include newly verified files. New photo scans save compact dHash codes together with their indexed input revisions. Published groups, stacking and multi-algorithm evidence are separate operations.

To reproduce the comparator benchmark on 100,000 deterministic signatures, run `PHOTOPRISM_BENCH_DHASH=1 go test ./internal/similarity -run '^TestDHash100k$' -count=1 -v`. This reports retained heap, per-file p50/p95, first global page and time to exhaust all global pages. The `TestDHashExactPairs` oracle covers the flat and block-index paths, threshold boundaries, multi-file photos and pagination.

### Reviewing matches

Group and dHash searches accept optional inclusive maximum scores and a stack filter (`all`, `stacked`, or `unstacked`). Native files under the same library item and logical items sharing a saved stack qualify as stacked. Native file pairs follow logical pairs in the dHash cursor.

**Show comparison** cycles through photos or matched video samples. Photo-in-video scores use every eligible sample within the selected interval. VPDQ uses the matching samples on the winning temporal alignment. The frame service uses the scanner’s one-frame-per-second FFmpeg filter and the original frame timestamp for playback. Whole-video algorithms use simultaneous playback from the beginning. When a published match lacks verifiable input revisions, the comparison reports partial coverage.

**Stack selected files** reviews one finding under the current filters. The server checks visibility, version, score range, membership and the requested quorum again before saving. An individually confirmed match on a partially covered algorithm can be saved. The preview's **Stack these results** action requires a complete preview. Photo-in-video evidence is for review only.

**Stack all** evaluates every page with the displayed search filters and stacking confirmation count. It reports changed stacks, added files and skipped findings. Already stacked files, conflicts between existing stacks, overlapping groups and photo-in-video review matches are not merged. The operation is transactional and selects the highest-resolution default, using file size to break ties. With partial scan or signature coverage, it applies only to currently found results and the confirmation dialog reports the incomplete coverage. dHash pairs are processed as direct-match stars without storing the entire pair set.

SHA-1 equality is fixed at 100%. The scan catalog orders the first pass by photo, audio, video, and photo-in-video, using estimated extraction and comparison costs within each phase.

### Revisão do texto nas fotos

A prévia individual dos grupos e pares lê o texto das fotos selecionadas com Tesseract no próprio servidor. Letras, números, moedas, percentuais e separadores internos de datas e valores participam da comparação. Espaços, caixa e acentos são normalizados. O servidor compara o documento e as linhas reconhecidas em posições próximas. Uma mudança significativa pede revisão manual mesmo quando os hashes visuais concordam. Duas fotos sem texto reconhecido seguem a sugestão visual anterior.

A listagem e **Mostrar comparação** exibem a ação sugerida, o motivo e a evidência de OCR. Uma linha só fornece evidência quando cada palavra atinge 90 de confiança no Tesseract e as palavras constam no vocabulário dos modelos instalados. São exigidas duas palavras com oito letras no total, ou um número acompanhado de uma palavra com pelo menos quatro letras. Leituras curtas ou descartadas por ruído são neutras. Uma divergência exibe os nomes dos arquivos e o trecho reconhecido em cada lado. Leitura incerta ou indisponível também exige uma decisão individual. Nenhum texto é enviado a um serviço externo. A escolha manual explícita permanece disponível. Ações em lote pulam os grupos que exigem revisão ou ainda não têm leitura no cache. Os cartões visíveis, o comparativo e a operação de combinar preenchem esse cache sob demanda, fora da transação do banco. A chave considera SHA-1, versão do extrator, idioma e revisão da prévia. Os modelos de idioma seguem a opção existente PHOTOPRISM_OCR_LANGUAGES.
